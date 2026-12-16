package httpapi

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"relaynest/server/internal/health"
	"relaynest/server/internal/webui"
)

type AuthHandlers interface {
	Login(http.ResponseWriter, *http.Request)
	GetSession(http.ResponseWriter, *http.Request)
	Logout(http.ResponseWriter, *http.Request)
}

type InstanceHandlers interface {
	GetInstance(http.ResponseWriter, *http.Request)
}

type BotHandlers interface {
	ListBots(http.ResponseWriter, *http.Request)
	CreateBot(http.ResponseWriter, *http.Request)
	PatchBot(http.ResponseWriter, *http.Request)
}

type ClaimHandlers interface {
	ClaimEvents(http.ResponseWriter, *http.Request)
}

type DeliveryLeaseHandlers interface {
	AckDelivery(http.ResponseWriter, *http.Request)
	RenewDelivery(http.ResponseWriter, *http.Request)
}

type MessageHandlers interface {
	CreateBotMessage(http.ResponseWriter, *http.Request)
}

type WebhookHandlers interface {
	CreateWebhookMessage(http.ResponseWriter, *http.Request)
}

type BotMessageEditHandlers interface {
	EditBotMessage(http.ResponseWriter, *http.Request)
}

type ClientMessageHandlers interface {
	CreateClientMessage(http.ResponseWriter, *http.Request)
}

type ClientHistoryHandlers interface {
	ListClientMessages(http.ResponseWriter, *http.Request)
	GetClientMessage(http.ResponseWriter, *http.Request)
}

type ClientCallbackHandlers interface {
	CreateCallback(http.ResponseWriter, *http.Request)
}

type ClientReadHandlers interface {
	UpdateClientRead(http.ResponseWriter, *http.Request)
}

type AttachmentHandlers interface {
	UploadAttachment(http.ResponseWriter, *http.Request)
}

type AttachmentDownloadHandlers interface {
	DownloadAttachment(http.ResponseWriter, *http.Request)
}

type DeviceHandlers interface {
	ListDeviceSessions(http.ResponseWriter, *http.Request)
	RevokeDeviceSession(http.ResponseWriter, *http.Request)
}

// DevicePushHandlers 独立声明当前Android设备能力，不扩大既有设备路由接口。
type DevicePushHandlers interface {
	GetCurrentPush(http.ResponseWriter, *http.Request)
	PutCurrentPush(http.ResponseWriter, *http.Request)
	DeleteCurrentPush(http.ResponseWriter, *http.Request)
	GetCurrentNotifications(http.ResponseWriter, *http.Request)
	PutCurrentNotifications(http.ResponseWriter, *http.Request)
}

func New(h *health.Handler, authentication ...AuthHandlers) http.Handler {
	mux := http.NewServeMux()
	// 探测不依赖登录能力；未装配持久化存储时也保持失败关闭。
	probe := NewInstanceHandler(nil).GetInstance
	if len(authentication) > 0 && authentication[0] != nil {
		a := authentication[0]
		if instance, ok := a.(InstanceHandlers); ok {
			probe = instance.GetInstance
		}
		if c, ok := a.(ClaimHandlers); ok {
			mux.HandleFunc("POST /api/v1/bot/events/claim", c.ClaimEvents)
		}
		if l, ok := a.(DeliveryLeaseHandlers); ok {
			mux.HandleFunc("POST /api/v1/bot/deliveries/{id}/ack", l.AckDelivery)
			mux.HandleFunc("POST /api/v1/bot/deliveries/{id}/renew", l.RenewDelivery)
		}
		if m, ok := a.(MessageHandlers); ok {
			mux.HandleFunc("POST /api/v1/bot/messages", m.CreateBotMessage)
		}
		if m, ok := a.(WebhookHandlers); ok {
			mux.HandleFunc("POST /api/v1/webhooks/{bot_id}", m.CreateWebhookMessage)
		}
		if m, ok := a.(BotMessageEditHandlers); ok {
			mux.HandleFunc("PATCH /api/v1/bot/messages/{id}", m.EditBotMessage)
		}
		if m, ok := a.(ClientMessageHandlers); ok {
			mux.HandleFunc("POST /api/v1/client/bots/{id}/messages", m.CreateClientMessage)
		}
		if history, ok := a.(ClientHistoryHandlers); ok {
			mux.HandleFunc("GET /api/v1/client/bots/{id}/messages", history.ListClientMessages)
			mux.HandleFunc("GET /api/v1/client/messages/{id}", history.GetClientMessage)
		}
		if c, ok := a.(ClientCallbackHandlers); ok {
			mux.HandleFunc("POST /api/v1/client/bots/{id}/callbacks", c.CreateCallback)
		}
		if read, ok := a.(ClientReadHandlers); ok {
			mux.HandleFunc("PUT /api/v1/client/bots/{id}/read", read.UpdateClientRead)
		}
		if uploads, ok := a.(AttachmentHandlers); ok {
			mux.HandleFunc("POST /api/v1/attachments", uploads.UploadAttachment)
		}
		if downloads, ok := a.(AttachmentDownloadHandlers); ok {
			mux.HandleFunc("GET /api/v1/attachments/{id}", downloads.DownloadAttachment)
		}
		mux.HandleFunc("POST /api/v1/auth/login", a.Login)
		mux.HandleFunc("GET /api/v1/auth/session", a.GetSession)
		mux.HandleFunc("POST /api/v1/auth/logout", a.Logout)
		if d, ok := a.(DeviceHandlers); ok {
			mux.HandleFunc("GET /api/v1/devices", d.ListDeviceSessions)
			mux.HandleFunc("DELETE /api/v1/devices/{id}/session", d.RevokeDeviceSession)
		}
		if d, ok := a.(DevicePushHandlers); ok {
			mux.HandleFunc("GET /api/v1/devices/current/push", d.GetCurrentPush)
			mux.HandleFunc("PUT /api/v1/devices/current/push", d.PutCurrentPush)
			mux.HandleFunc("DELETE /api/v1/devices/current/push/{provider}", d.DeleteCurrentPush)
			mux.HandleFunc("GET /api/v1/devices/current/notifications", d.GetCurrentNotifications)
			mux.HandleFunc("PUT /api/v1/devices/current/notifications", d.PutCurrentNotifications)
		}
		if b, ok := a.(BotHandlers); ok {
			mux.HandleFunc("GET /api/v1/admin/bots", b.ListBots)
			mux.HandleFunc("POST /api/v1/admin/bots", b.CreateBot)
			mux.HandleFunc("PATCH /api/v1/admin/bots/{id}", b.PatchBot)
		}
	}
	mux.HandleFunc("/api/v1/instance", probe)
	mux.HandleFunc("GET /health/live", h.Live)
	mux.HandleFunc("GET /health/ready", h.Ready)
	// 精确挂载管理首页和构建资源，未知 API 不回落为 HTML。
	static := webui.New()
	mux.Handle("GET /{$}", static)
	mux.Handle("GET /assets/", static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 在 ServeMux 清理路径前拒绝探测别名和非规范下载路径，避免重定向复制查询串。
		escaped := r.URL.EscapedPath()
		cleaned := path.Clean(escaped)
		changed := cleaned != escaped
		// ServeMux 还会保留尾斜杠，下载路径自身带尾斜杠也要拒绝。
		if strings.HasSuffix(escaped, "/") && cleaned != "/" {
			cleaned += "/"
		}
		download := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			changed && (hasDownloadPrefix(escaped) || hasDownloadPrefix(cleaned))
		if redirectsToInstanceProbe(escaped, cleaned) || download {
			probeHeaders(w)
			probeError(w, 400, "INVALID_REQUEST", "请求无效", false)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// 先按字面斜杠分段再解码，避免把段内的 %2F 当成路由分隔符。
func hasDownloadPrefix(escaped string) bool {
	rest, ok := strings.CutPrefix(escaped, "/")
	if !ok {
		return false
	}
	for _, want := range []string{"api", "v1", "attachments"} {
		segment, tail, found := strings.Cut(rest, "/")
		decoded, err := url.PathUnescape(segment)
		if !found || err != nil || decoded != want {
			return false
		}
		rest = tail
	}
	return true
}

func redirectsToInstanceProbe(escapedPath, cleaned string) bool {
	if cleaned == escapedPath {
		return false
	}
	segments := strings.Split(cleaned, "/")
	if len(segments) != 4 || segments[0] != "" {
		return false
	}
	for i, want := range []string{"api", "v1", "instance"} {
		segment, err := url.PathUnescape(segments[i+1])
		if err != nil || segment != want {
			return false
		}
	}
	return true
}
