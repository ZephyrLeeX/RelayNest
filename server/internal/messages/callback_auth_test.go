package messages_test

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"relaynest/server/internal/auth"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/httpapi"
	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

type clicker struct {
	sessions *auth.SessionStore
	actor    auth.AdminRequest
	repo     *messages.Repository
}

func androidClicker(t *testing.T, s *storage.Store, device string) clicker {
	t.Helper()
	sessions := auth.NewSessionStore(s)
	_, secret, err := sessions.Create(t.Context(), 1, auth.SessionInput{ClientType: "android", DeviceID: device, DeviceName: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	var instance string
	if err = s.Read(t.Context(), func(tx *sql.Tx) error { instance, err = storage.ReadInstanceIDTx(t.Context(), tx); return err }); err != nil {
		t.Fatal(err)
	}
	policy, err := httpapi.NewOriginPolicy("https://relaynest.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "https://relaynest.test/client/callback", nil)
	req.Header.Set("Authorization", "Bearer "+secret.Token)
	req.Header.Set("X-RelayNest-Instance-ID", instance)
	actor, ok := auth.NewRequestSecurity(sessions, policy).Authorize(httptest.NewRecorder(), req, auth.RequestWrite)
	if !ok {
		t.Fatal("未通过真实会话鉴权")
	}
	return clicker{sessions, actor, messages.New(s)}
}

// 模拟受信调用方，提交失败不得发布候选。
func (c clicker) click(ctx context.Context, bot, key string, in messages.CallbackRequest) (messages.CallbackReceipt, error) {
	var out messages.CallbackReceipt
	err := c.sessions.WithAuthorizedWrite(ctx, c.actor, func(tx *sql.Tx) error {
		var err error
		out, err = c.repo.CreateCallbackTx(ctx, tx, c.actor.Session.ID, bot, key, in)
		return err
	})
	if err != nil {
		return messages.CallbackReceipt{}, err
	}
	return out, nil
}

func TestCallbackAuthorizedCommit(t *testing.T) {
	ctx := t.Context()
	s, err := storage.Open(ctx, storage.Config{Path: filepath.Join(t.TempDir(), "auth.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(q string) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO administrator VALUES(1,'admin','test',1)")
	b := bots.New(s)
	created, _, err := b.Create(ctx, bots.CreateRequest{Name: "test", Enabled: true, Capabilities: bots.Capabilities{Send: true, Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	bot := created.Bot.ID
	actor, err := b.Authenticate(ctx, bot, bots.APIToken, created.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	const key = "abcdefff-1234-4567-89ab-123456789abc"
	c := androidClicker(t, s, key)
	m, err := c.repo.CreateApplication(ctx, actor, messages.TextInput{BotID: bot, Format: "plain", Text: "seed"})
	if err != nil {
		t.Fatal(err)
	}
	value := "data"
	edit := messages.EditTextButtonsInput{BotID: bot, MessageID: m.Message.ID, ExpectedRevision: 1, Format: "plain", Buttons: [][]messages.Button{{{ID: "id", Label: "label", CallbackData: &value}}}}
	if _, err = c.repo.EditIdempotentApplication(ctx, actor, key, messages.EditApplicationInput{EditCurrentReplyInput: messages.EditCurrentReplyInput{EditTextButtonsInput: edit}}); err != nil {
		t.Fatal(err)
	}
	in := messages.CallbackRequest{MessageID: m.Message.ID, MessageRevision: 2, ButtonID: "id"}
	fail := func() {
		t.Helper()
		if out, err := c.click(ctx, bot, key, in); err == nil || out != (messages.CallbackReceipt{}) {
			t.Fatal("越权或提交失败泄漏回执")
		}
	}
	exec("CREATE TRIGGER revoke AFTER INSERT ON idempotency BEGIN UPDATE sessions SET revoked=1;END")
	fail()
	exec("DROP TRIGGER revoke")
	first, err := c.click(ctx, bot, key, in)
	if err != nil || first.CallbackData != value {
		t.Fatal(err)
	}
	original := c.actor
	c.actor.Session.DeviceID = "forged"
	fail()
	c.actor = original
	exec("UPDATE administrator SET auth_generation=2")
	fail()
}
