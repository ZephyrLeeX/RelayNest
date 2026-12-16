package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/auth"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/delivery"
	"relaynest/server/internal/devices"
	"relaynest/server/internal/health"
	"relaynest/server/internal/httpapi"
	"relaynest/server/internal/messages"
	"relaynest/server/internal/push"
	"relaynest/server/internal/storage"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "instance" {
		os.Exit(runInstance(context.Background(), os.Args[2:], os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		if err := runAdmin(context.Background(), os.Args[2:], os.Stdin, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := runServer(ctx, os.Args[1:])
	stop()
	if err != nil {
		logger.Error("启动或服务退出失败", "code", err.Error())
		os.Exit(1)
	}
	logger.Info("服务已停止", "code", "shutdown_complete")
}

// 在返回 main 前释放资源，避免 os.Exit 跳过 defer。
func runServer(ctx context.Context, args []string) (result error) {
	flags := flag.NewFlagSet("relaynest", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	addr := flags.String("listen", "127.0.0.1:8080", "HTTP监听地址")
	db := flags.String("db", "", "数据库文件路径（必填）")
	externalOrigin := flags.String("external-origin", "", "外部 HTTPS Origin（必填）")
	attachmentDir := flags.String("attachments-dir", "", "附件卷目录（默认数据库路径加 .attachments，生产应挂载独立持久卷）")
	limits := attachments.DefaultLimits()
	flags.Int64Var(&limits.Image, "image-max-bytes", limits.Image, "图片实际字节上限（正 int64）")
	flags.Int64Var(&limits.File, "file-max-bytes", limits.File, "文件实际字节上限（正 int64）")
	var proxies proxyFlags
	flags.Var(&proxies, "trusted-proxy", "可信代理 IP/CIDR（可重复，默认不信任任何代理）")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(os.Stderr)
			flags.PrintDefaults()
			return nil
		}
		return errors.New("configuration_failed")
	}
	if flags.NArg() != 0 {
		return errors.New("configuration_failed")
	}
	if *db == "" || *db == ":memory:" || limits.Image <= 0 || limits.File <= 0 {
		return errors.New("configuration_failed")
	}
	// 正常启动可新建文件；在迁移/读取身份之前持共享锁，并晚于 Store 释放。
	// 该锁仅协调本版 HTTP 进程，人工停止旧版本和其他写者仍是维护前置。
	lockFile, err := os.OpenFile(*db, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return errors.New("database_process_lock_failed")
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return errors.New("database_process_lock_failed")
	}
	store, authentication, err := authenticationDependencies(ctx, *db, *externalOrigin, proxies)
	if err != nil {
		return errors.New("configuration_or_storage_failed")
	}
	defer func() {
		if err := store.Close(); err != nil {
			result = errors.Join(result, errors.New("storage_close_failed"))
		}
	}()
	if *attachmentDir == "" {
		*attachmentDir = *db + ".attachments"
	}
	files, err := attachments.OpenFiles(*attachmentDir)
	if err != nil {
		return errors.New("attachment_storage_failed")
	}
	defer func() {
		if err := files.Close(); err != nil {
			result = errors.Join(result, errors.New("attachment_storage_close_failed"))
		}
	}()
	authentication.AttachmentHandler = httpapi.NewAttachmentHandler(store, files, limits, authentication.attachmentAuthorize)
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return errors.New("listen_failed")
	}
	defer ln.Close()
	// Store.Read 复核数据库文件锚和实例身份，附件检查也使用已打开的卷。
	// 这些只读探测在处理就绪请求时运行，不参与启动和消息处理。
	readiness := health.New(func(ctx context.Context) error {
		if err := store.Read(ctx, func(*sql.Tx) error { return nil }); err != nil {
			return err
		}
		return files.CheckVolume(ctx)
	})
	if err := serve(ctx, ln, readiness, authentication); err != nil {
		return errors.New("http_failed")
	}
	return nil
}

func serve(ctx context.Context, ln net.Listener, h *health.Handler, authentication ...httpapi.AuthHandlers) error {
	srv := &http.Server{
		Handler:           httpapi.New(h, authentication...),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	result := make(chan error, 1)
	go func() { result <- srv.Serve(ln) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
	}
	h.Stop()
	// 信号上下文已取消；单独给在途请求留出有界排空时间。
	drain, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(drain); err != nil {
		// 超时后强制关闭连接，不能让残留连接阻塞进程退出。
		closeErr := srv.Close()
		<-result
		return errors.Join(err, closeErr)
	}
	err := <-result
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// 未显式声明的代理一律不可信，不由监听地址或环回地址推导。
type proxyFlags []string

func (p *proxyFlags) String() string         { return "" }
func (p *proxyFlags) Set(value string) error { *p = append(*p, value); return nil }

func authenticationDependencies(ctx context.Context, path, externalOrigin string, proxies []string) (*storage.Store, *managementHandlers, error) {
	policy, err := httpapi.NewOriginPolicy(externalOrigin, proxies)
	if err != nil {
		return nil, nil, err
	}
	store, err := storage.Open(ctx, storage.Config{Path: path})
	if err != nil {
		return nil, nil, err
	}
	sessions := auth.NewSessionStore(store)
	security := auth.NewRequestSecurity(sessions, policy)
	botRepo := bots.New(store)
	messageRepo := messages.NewWithFirstCreate(store, func(ctx context.Context, tx *sql.Tx, created messages.Created) error {
		event := push.SyncEvent{MessageID: created.Message.ID, BotID: created.Message.BotID, BotSeq: created.Message.BotSeq, TargetChangeSeq: int64(created.LastChangeSeq), CreatedAt: created.Message.CreatedAt}
		if err := push.EnqueueSyncTx(ctx, tx, event); err != nil {
			return err
		}
		// 仅 Bot API 的首次创建在同一消息事务内生成 Alert。
		if created.Message.Sender == messages.Application {
			return push.EnqueueAlertTx(ctx, tx, event)
		}
		return nil
	})
	claim := httpapi.NewClaimHandler(botRepo, delivery.NewPoller(store))
	return store, &managementHandlers{
		Handler:              auth.NewHandler(store, sessions, policy),
		InstanceHandler:      httpapi.NewInstanceHandler(store),
		BotHandler:           httpapi.NewBotHandler(botRepo, botAuthorization(sessions, security)),
		ClaimHandler:         claim,
		DeliveryLeaseHandler: httpapi.NewDeliveryLeaseHandler(claim, store),
		// 未装配已核平台资格时仅拒vendor激活；FCM/none偏好与两通道登记仍独立可用。
		DeviceHandler:       devices.NewHandlerWithPush(sessions, security, devices.NewPushRepository(store, sessions, nil)),
		MessageHandler:      httpapi.NewMessageHandler(botRepo, messageRepo, clientMessageAuthorization(sessions, security)),
		MessageEditHandler:  httpapi.NewMessageEditHandler(botRepo, messageRepo, store.Write),
		ReadHandler:         httpapi.NewReadHandler(clientMessageAuthorization(sessions, security)),
		attachmentAuthorize: clientMessageAuthorization(sessions, security),
	}, nil
}

// clientMessageAuthorization 仅允许 Android Bearer，实例门禁及会话复核沿用公共安全入口。
func clientMessageAuthorization(sessions *auth.SessionStore, security *auth.RequestSecurity) httpapi.BotAuthorize {
	return func(w http.ResponseWriter, r *http.Request, write bool) (httpapi.BotAccess, bool) {
		if len(r.Header.Values("Authorization")) == 0 || len(r.CookiesNamed("relaynest_session")) > 0 {
			auth.WriteSessionErrorRequired(w, auth.ErrInvalidSession)
			return httpapi.BotAccess{}, false
		}
		mode := auth.RequestRead
		if write {
			mode = auth.RequestWrite
		}
		actor, ok := security.AuthorizeRequired(w, r, mode)
		if !ok {
			return httpapi.BotAccess{}, false
		}
		if actor.Session.ClientType != "android" {
			auth.WriteSessionErrorRequired(w, auth.ErrInvalidSession)
			return httpapi.BotAccess{}, false
		}
		return httpapi.BotAccess{AndroidSessionID: actor.Session.ID, Read: func(ctx context.Context, fn func(*sql.Tx) error) error {
			_, _, err := sessions.WithAuthorizedRead(ctx, actor, fn)
			return err
		}, Write: func(ctx context.Context, fn func(*sql.Tx) error) error {
			return sessions.WithAuthorizedWrite(ctx, actor, fn)
		}, WriteAndroid: func(ctx context.Context, fn func(*sql.Tx, string) error) error {
			return sessions.WithAuthorizedWrite(ctx, actor, func(tx *sql.Tx) error {
				return fn(tx, actor.Session.ID)
			})
		}, SessionError: auth.WriteSessionErrorRequired}, true
	}
}

// botAuthorization 只将经公共入口签发的身份绑定至受控事务能力。
func botAuthorization(sessions *auth.SessionStore, security *auth.RequestSecurity) httpapi.BotAuthorize {
	return func(w http.ResponseWriter, r *http.Request, write bool) (httpapi.BotAccess, bool) {
		mode := auth.RequestRead
		if write {
			mode = auth.RequestWrite
		}
		actor, ok := security.Authorize(w, r, mode)
		if !ok {
			return httpapi.BotAccess{}, false
		}
		// 闭包保留私有 actor；业务只能使用会话存储创建的 Tx，不能自行嵌套 Write。
		return httpapi.BotAccess{
			Read: func(ctx context.Context, fn func(*sql.Tx) error) error {
				_, _, err := sessions.WithAuthorizedRead(ctx, actor, fn)
				return err
			},
			Write: func(ctx context.Context, fn func(*sql.Tx) error) error {
				return sessions.WithAuthorizedWrite(ctx, actor, fn)
			},
			SessionError: auth.WriteSessionError,
		}, true
	}
}

// 合并路由能力，认证与 Bot handler 使用同一会话仓储和来源政策。
type managementHandlers struct {
	*auth.Handler
	*httpapi.InstanceHandler
	*httpapi.BotHandler
	*httpapi.ClaimHandler
	*httpapi.DeliveryLeaseHandler
	*httpapi.MessageHandler
	*httpapi.MessageEditHandler
	*httpapi.ReadHandler
	*httpapi.AttachmentHandler
	attachmentAuthorize httpapi.BotAuthorize
	DeviceHandler       *devices.Handler
}

// 在装配层适配路由能力，避免 httpapi 反向导入依赖它的 auth/devices。
func (h *managementHandlers) ListDeviceSessions(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.ListDeviceSessions(w, r)
}
func (h *managementHandlers) RevokeDeviceSession(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.RevokeDeviceSession(w, r)
}
func (h *managementHandlers) GetCurrentPush(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.GetCurrentPush(w, r)
}
func (h *managementHandlers) PutCurrentPush(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.PutCurrentPush(w, r)
}
func (h *managementHandlers) DeleteCurrentPush(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.DeleteCurrentPush(w, r)
}
func (h *managementHandlers) GetCurrentNotifications(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.GetCurrentNotifications(w, r)
}
func (h *managementHandlers) PutCurrentNotifications(w http.ResponseWriter, r *http.Request) {
	h.DeviceHandler.PutCurrentNotifications(w, r)
}
