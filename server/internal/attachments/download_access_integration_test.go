package attachments_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"relaynest/server/internal/attachments"
	"relaynest/server/internal/auth"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/delivery"
	"relaynest/server/internal/httpapi"
	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

type downloadFixture struct {
	t        *testing.T
	cfg      storage.Config
	s, other *storage.Store
	bot      bots.Created
	identity bots.Identity
	sessions *auth.SessionStore
	actor    auth.AdminRequest
	files    *attachments.Files
}

func downloadOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *downloadFixture) open() {
	for _, ptr := range []**storage.Store{&f.s, &f.other} {
		s, err := storage.Open(f.t.Context(), f.cfg)
		downloadOK(f.t, err)
		f.t.Cleanup(func() { s.Close() })
		*ptr = s
	}
}

func (f *downloadFixture) exec(q string, args ...any) {
	f.t.Helper()
	downloadOK(f.t, f.s.Write(f.t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }))
}

func setupDownload(t *testing.T) *downloadFixture {
	ctx := t.Context()
	dir := t.TempDir()
	f := &downloadFixture{t: t, cfg: storage.Config{Path: filepath.Join(dir, "test.sqlite")}}
	f.open()
	files, err := attachments.OpenFiles(filepath.Join(dir, "files"))
	downloadOK(t, err)
	t.Cleanup(func() { files.Close() })
	f.files = files
	b := bots.New(f.s)
	f.bot, _, err = b.Create(ctx, bots.CreateRequest{Name: "test", Enabled: true, Capabilities: bots.Capabilities{Send: true, Receive: true}})
	downloadOK(t, err)
	f.identity, err = b.Authenticate(ctx, f.bot.Bot.ID, bots.APIToken, f.bot.APIToken.Token)
	downloadOK(t, err)
	f.exec("INSERT INTO administrator VALUES(1,'admin','test',1)")
	f.sessions = auth.NewSessionStore(f.s)
	_, secret, err := f.sessions.Create(ctx, 1, auth.SessionInput{ClientType: "android", DeviceID: uuid.NewString(), DeviceName: "phone"})
	downloadOK(t, err)
	var instance string
	downloadOK(t, f.s.Read(ctx, func(tx *sql.Tx) error { var e error; instance, e = storage.ReadInstanceIDTx(ctx, tx); return e }))
	policy, err := httpapi.NewOriginPolicy("https://relaynest.test", nil)
	downloadOK(t, err)
	req := httptest.NewRequest("POST", "https://relaynest.test/attachments", nil)
	req.Header.Set("Authorization", "Bearer "+secret.Token)
	req.Header.Set("X-RelayNest-Instance-ID", instance)
	var ok bool
	f.actor, ok = auth.NewRequestSecurity(f.sessions, policy).Authorize(httptest.NewRecorder(), req, auth.RequestWrite)
	if !ok {
		t.Fatal("Android 会话鉴权失败")
	}
	return f
}

func (f *downloadFixture) admin(ctx context.Context, fn func(*sql.Tx) error) error {
	return f.sessions.WithAuthorizedWrite(ctx, f.actor, fn)
}

func (f *downloadFixture) upload() messages.AttachmentReference {
	u, err := attachments.NewUploader(attachments.New(f.s), f.files, attachments.DefaultLimits(), f.admin)
	downloadOK(f.t, err)
	a, err := u.Upload(f.t.Context(), attachments.Input{Identity: "administrator", BotID: f.identity.BotID(), Kind: "file", Key: uuid.NewString(), Filename: "test.txt", MediaType: "text/plain"}, strings.NewReader("body"))
	downloadOK(f.t, err)
	return messages.AttachmentReference{ID: a.ID, Kind: a.Kind}
}

func (f *downloadFixture) check(i bots.Identity, id string, want error) {
	f.t.Helper()
	ctx := f.t.Context()
	err := f.other.Write(ctx, func(tx *sql.Tx) error {
		a, e := attachments.New(f.other).BotDownloadTx(ctx, tx, i, id)
		if e == nil && (a.ID != strings.ToLower(id) || a.BotID != i.BotID() || a.Size != 4 || a.State != "ready") || e != nil && !reflect.DeepEqual(a, attachments.Attachment{}) {
			f.t.Error("候选与授权不一致")
		}
		return e
	})
	if !errors.Is(err, want) {
		f.t.Fatalf("下载授权错误 %v，期望 %v", err, want)
	}
}

func (f *downloadFixture) claim() delivery.Claimed {
	ctx := f.t.Context()
	var jobs []delivery.Claimed
	downloadOK(f.t, f.s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		jobs, err = delivery.ClaimPendingTx(ctx, tx, f.identity, "consumer", 1, time.Now())
		return err
	}))
	if len(jobs) != 1 {
		f.t.Fatal("未领取到投递")
	}
	return jobs[0]
}

func TestDownloadAccessApplicationAndCallback(t *testing.T) {
	f := setupDownload(t)
	ctx := t.Context()
	b := bots.New(f.s)
	repo := messages.New(f.s)
	old, next := f.upload(), f.upload()
	i := f.identity
	f.check(i, old.ID, bots.ErrNotFound)
	created, err := repo.CreateIdempotentApplication(ctx, i, uuid.NewString(), messages.CreateRequest{Format: "plain", Attachments: []messages.AttachmentReference{old}}, nil)
	downloadOK(t, err)
	f.check(i, strings.ToUpper(old.ID), nil)
	webhook, err := b.Authenticate(ctx, i.BotID(), bots.WebhookKey, f.bot.WebhookKey.Key)
	downloadOK(t, err)
	f.check(webhook, old.ID, bots.ErrForbidden)
	other, _, err := b.Create(ctx, bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Send: true, Receive: true}})
	downloadOK(t, err)
	foreign, err := b.Authenticate(ctx, other.Bot.ID, bots.APIToken, other.APIToken.Token)
	downloadOK(t, err)
	f.check(foreign, old.ID, bots.ErrNotFound)
	data := "value"
	edit := messages.EditTextButtonsInput{BotID: i.BotID(), MessageID: created.Message.ID, ExpectedRevision: 1, Format: "plain", Buttons: [][]messages.Button{{{ID: "id", Label: "click", CallbackData: &data}}}}
	_, err = repo.EditIdempotentApplication(ctx, i, uuid.NewString(), messages.EditApplicationInput{EditCurrentReplyInput: messages.EditCurrentReplyInput{EditTextButtonsInput: edit}, Attachments: []messages.AttachmentReference{next}})
	downloadOK(t, err)
	f.check(i, old.ID, bots.ErrNotFound)
	f.check(i, next.ID, nil)
	downloadOK(t, f.admin(ctx, func(tx *sql.Tx) error {
		_, e := repo.CreateCallbackTx(ctx, tx, f.actor.Session.ID, i.BotID(), uuid.NewString(), messages.CallbackRequest{MessageID: created.Message.ID, MessageRevision: 2, ButtonID: "id"})
		return e
	}))
	job := f.claim()
	// 保留点击快照，但撤回 send 后旧双能力身份也不能凭回调领取下载。
	f.exec("UPDATE bots SET can_send=0 WHERE id=?", i.BotID())
	f.check(i, next.ID, bots.ErrNotFound)
	f.exec("UPDATE bots SET can_receive=0 WHERE id=?", i.BotID())
	f.check(i, next.ID, bots.ErrForbidden)
	f.exec("UPDATE bots SET can_send=1 WHERE id=?", i.BotID())
	f.check(i, next.ID, nil)
	f.exec("UPDATE bots SET enabled=0 WHERE id=?", i.BotID())
	f.check(i, next.ID, bots.ErrForbidden)
	downloadOK(t, f.admin(ctx, func(tx *sql.Tx) error {
		var count int
		if e := tx.QueryRow("SELECT count(*) FROM interaction_attachments WHERE event_id=? AND attachment_id=?", job.EventID, next.ID).Scan(&count); e != nil {
			return e
		}
		if count != 1 {
			t.Error("缺少回调保护引用")
		}
		a, e := attachments.New(f.s).AdministratorDownloadTx(ctx, tx, f.actor.Session.ID, next.ID)
		if a.ID != next.ID {
			t.Error("停用后管理员历史不可用")
		}
		return e
	}))
	web, _, err := f.sessions.Create(ctx, 1, auth.SessionInput{ClientType: "web", DeviceName: "web"})
	downloadOK(t, err)
	err = f.s.Write(ctx, func(tx *sql.Tx) error {
		_, e := attachments.New(f.s).AdministratorDownloadTx(ctx, tx, web.ID, next.ID)
		return e
	})
	if !errors.Is(err, bots.ErrUnauthorized) {
		t.Fatal("Web 会话越权", err)
	}
}

func TestDownloadAccessClaimAndRestart(t *testing.T) {
	f := setupDownload(t)
	ctx := t.Context()
	i := f.identity
	ref, unused := f.upload(), f.upload()
	create := func() {
		downloadOK(t, f.admin(ctx, func(tx *sql.Tx) error {
			_, e := messages.New(f.s).CreateIdempotentAdministratorTx(ctx, tx, i.BotID(), uuid.NewString(), messages.CreateRequest{Format: "plain", Attachments: []messages.AttachmentReference{ref}}, nil)
			return e
		}))
	}
	create()
	f.check(i, ref.ID, bots.ErrNotFound)
	first := f.claim()
	f.check(i, ref.ID, nil)
	f.check(i, unused.ID, bots.ErrNotFound)
	f.exec("UPDATE bots SET can_receive=0 WHERE id=?", i.BotID())
	f.check(i, ref.ID, bots.ErrNotFound)
	f.exec("UPDATE bots SET can_receive=1,can_send=0 WHERE id=?", i.BotID())
	receive, err := bots.New(f.s).Authenticate(ctx, i.BotID(), bots.APIToken, f.bot.APIToken.Token)
	downloadOK(t, err)
	f.check(receive, ref.ID, nil)
	f.check(receive, unused.ID, bots.ErrNotFound)
	// ACK 尚无公开实现，按其删除投递的持久终态验证引用同步失效。
	f.exec("DELETE FROM deliveries WHERE event_id=?", first.EventID)
	f.check(receive, ref.ID, bots.ErrNotFound)
	create()
	f.claim()
	downloadOK(t, f.s.Close())
	downloadOK(t, f.other.Close())
	f.open()
	f.check(receive, ref.ID, nil)
	f.exec("UPDATE attachments SET state='missing' WHERE id=?", ref.ID)
	f.check(receive, ref.ID, bots.ErrNotFound)
	f.exec("UPDATE attachments SET state='ready' WHERE id=?", ref.ID)
	b := bots.New(f.s)
	token, _, err := b.RotateAPIToken(ctx, i.BotID())
	downloadOK(t, err)
	f.check(receive, ref.ID, bots.ErrUnauthorized)
	fresh, err := b.Authenticate(ctx, i.BotID(), bots.APIToken, token.Token)
	downloadOK(t, err)
	f.check(fresh, ref.ID, bots.ErrNotFound)
	// 模拟缺表。依赖故障须上抛，不能伪装成资源不存在。
	f.exec("ALTER TABLE delivery_attachments RENAME TO broken_refs")
	err = f.other.Write(ctx, func(tx *sql.Tx) error {
		a, e := attachments.New(f.other).BotDownloadTx(ctx, tx, fresh, ref.ID)
		if !reflect.DeepEqual(a, attachments.Attachment{}) {
			t.Error("存储失败泄漏候选")
		}
		return e
	})
	if err == nil || errors.Is(err, bots.ErrNotFound) || errors.Is(err, bots.ErrForbidden) || errors.Is(err, bots.ErrUnauthorized) {
		t.Fatal("未传播存储故障", err)
	}
}

// 未提交的当前写事务内撤销，不能被另一连接仍然有效的旧快照掩盖。
func TestDownloadAccessTransaction(t *testing.T) {
	f := setupDownload(t)
	ctx := t.Context()
	i := f.identity
	ref := f.upload()
	_, err := messages.New(f.s).CreateIdempotentApplication(ctx, i, uuid.NewString(), messages.CreateRequest{Format: "plain", Attachments: []messages.AttachmentReference{ref}}, nil)
	downloadOK(t, err)
	repo := attachments.New(f.other)
	for _, tc := range []struct {
		query string
		want  error
	}{
		{"UPDATE bots SET enabled=0", bots.ErrForbidden},
		{"UPDATE bot_credentials SET generation=generation+1", bots.ErrUnauthorized},
		{"DELETE FROM message_attachments", bots.ErrNotFound},
	} {
		err := f.s.Write(ctx, func(tx *sql.Tx) error {
			if _, e := tx.Exec(tc.query); e != nil {
				return e
			}
			_, e := repo.BotDownloadTx(ctx, tx, i, ref.ID)
			return e
		})
		if !errors.Is(err, tc.want) {
			t.Fatalf("未复核事务内变化 %s: %v", tc.query, err)
		}
		f.check(i, ref.ID, nil)
	}
}
