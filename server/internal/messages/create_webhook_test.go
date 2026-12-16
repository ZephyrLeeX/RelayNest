package messages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/storage"
)

func webhookIdentity(t *testing.T, f *fixture, key string) bots.Identity {
	t.Helper()
	id, err := f.b.Authenticate(messageContext, f.a.Bot.ID, bots.WebhookKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func webhookRequest() CreateRequest {
	data, url := "  参数<&>\n", "https://example.org/?a=1&b=2"
	return CreateRequest{Format: "plain", Buttons: [][]Button{{{ID: "cb", Label: "点击", CallbackData: &data}}, {{ID: "url", Label: "链接", URL: &url}}}}
}

func TestWebhookConcurrentRecovery(t *testing.T) {
	f := setupMessages(t)
	id := webhookIdentity(t, f, f.a.WebhookKey.Key)
	parent, err := f.r.CreateIdempotentApplication(messageContext, f.identity, idemKey, request(), nil)
	if err != nil {
		t.Fatal(err)
	}
	file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
	in := webhookRequest()
	reply := strings.ToUpper(parent.Message.ID)
	in.ReplyToMessageID = &reply
	in.Attachments = []AttachmentReference{{ID: strings.ToUpper(file.ID), Kind: file.Kind}}
	var calls atomic.Int32
	hook := func(context.Context, *sql.Tx, Created) error {
		calls.Add(1)
		return errors.New("Webhook 不应触发首次创建回调")
	}
	type result struct {
		out Created
		err error
	}
	done := make(chan result, 2)
	start := make(chan struct{})
	before := idemState(t, f.s)
	for _, store := range []*storage.Store{f.s, f.other} {
		go func() {
			<-start
			out, err := NewWithFirstCreate(store, hook).CreateIdempotentApplication(messageContext, id, idemKey, in, nil)
			done <- result{out, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	first := a.out
	if a.err != nil || b.err != nil || !reflect.DeepEqual(first, b.out) || calls.Load() != 0 || first.Delivery != nil || first.Message.Sender != Application || first.Message.ID == parent.Message.ID {
		t.Fatal(a.err, b.err, calls.Load())
	}
	after := idemState(t, f.s)
	for i, delta := range []int64{1, 0, 0, 0, 1, 1, 1, 1, 1} {
		if after[i]-before[i] != delta {
			t.Fatalf("事务增量 %d: %v -> %v", i, before, after)
		}
	}
	m := loadEditedMessage(t, f.other, f.a.Bot.ID, first.Message.ID)
	var buttons [][]Button
	if err := json.Unmarshal(m.ButtonsJSON, &buttons); err != nil || !reflect.DeepEqual(buttons, in.Buttons) || !reflect.DeepEqual(m.AttachmentRefs, []AttachmentReference{file}) || m.ReplyToMessageID == nil || *m.ReplyToMessageID != parent.Message.ID {
		t.Fatal("首版持久化错误", err)
	}
	edit := fullEditInput(EditTextButtonsInput{BotID: f.a.Bot.ID, MessageID: m.ID, ExpectedRevision: 1, Format: "plain", Text: "修改"})
	if _, err := f.r.EditIdempotentApplication(messageContext, id, idemKey, edit); !errors.Is(err, bots.ErrForbidden) {
		t.Fatal(err)
	}
	if _, err := f.r.EditIdempotentApplication(messageContext, f.identity, idemKey, edit); err != nil {
		t.Fatal(err)
	}
	execMessages(t, f.s, "DELETE FROM attachments")
	execMessages(t, f.s, "DELETE FROM messages WHERE id=?", parent.Message.ID)
	issued, _, err := f.b.RotateWebhookKey(messageContext, f.a.Bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	fresh := webhookIdentity(t, f, issued.Key)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.Open(messageContext, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	r := NewWithFirstCreate(reopened, hook)
	snapshot := editSnapshot(t, reopened)
	in.ReplyToMessageID = &parent.Message.ID
	in.Attachments[0] = file
	if got, err := r.CreateIdempotentApplication(messageContext, id, idemKey, in, nil); !errors.Is(err, bots.ErrUnauthorized) || !reflect.DeepEqual(got, Created{}) {
		t.Fatal(err)
	}
	if got, err := r.CreateIdempotentApplication(messageContext, fresh, idemKey, in, nil); err != nil || !reflect.DeepEqual(first, got) {
		t.Fatal("未恢复首版", err)
	}
	in.Buttons[0][0].Label += "!"
	if _, err := r.CreateIdempotentApplication(messageContext, fresh, idemKey, in, nil); !errors.Is(err, idempotency.ErrConflict) {
		t.Fatal(err)
	}
	if calls.Load() != 0 || !reflect.DeepEqual(snapshot, editSnapshot(t, reopened)) {
		t.Fatal("重放或冲突产生副作用")
	}
}

func TestWebhookButtonsAndPermissions(t *testing.T) {
	f := setupMessages(t)
	id := webhookIdentity(t, f, f.a.WebhookKey.Key)
	create := func(in CreateRequest, key string) error {
		_, err := f.r.CreateIdempotentApplication(messageContext, id, key, in, nil)
		return err
	}
	in := webhookRequest()
	if _, err := f.r.CreateIdempotentApplication(messageContext, f.identity, idemKey, in, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := idemAdmin(f, f.a.Bot.ID, idemKey, in); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	cb, url := in.Buttons[0][0], in.Buttons[1][0]
	badURL, large := "https://example.org/ x", strings.Repeat("界", 1366)
	before := editSnapshot(t, f.s)
	for i, buttons := range [][][]Button{
		nil, {{}}, {{cb}, {cb}}, {{cb, url, cb, url, cb, url}}, make([][]Button, 11),
		{{{ID: "x", Label: "x"}}}, {{{ID: "x", Label: "x", URL: url.URL, CallbackData: cb.CallbackData}}},
		{{{ID: "x", Label: "x", URL: &badURL}}}, {{{ID: "x", Label: "x", CallbackData: &large}}},
		{{{ID: "x", Label: strings.Repeat("界", 129), URL: url.URL}}}, {{{ID: "\xff", Label: "x", URL: url.URL}}},
	} {
		if err := create(CreateRequest{Format: "plain", Buttons: buttons}, idemKey); !errors.Is(err, ErrInvalid) {
			t.Fatal(i, err)
		}
	}
	if !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
		t.Fatal("无效输入写入")
	}
	*cb.CallbackData = strings.Repeat("界", 1365) + "!"
	if err := create(in, idemKey); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"enabled", "can_send", "can_receive"} {
		execMessages(t, f.s, "UPDATE bots SET "+field+"=0 WHERE id=?", f.a.Bot.ID)
		if err := create(in, idemKey); !errors.Is(err, bots.ErrForbidden) {
			t.Fatal(field, err)
		}
		if err := create(in, editSecondKey); !errors.Is(err, bots.ErrForbidden) {
			t.Fatal(field, err)
		}
		if field == "can_receive" {
			if err := create(CreateRequest{Format: "plain", Buttons: [][]Button{{url}}}, editSecondKey); err != nil {
				t.Fatal(err)
			}
		}
		execMessages(t, f.s, "UPDATE bots SET "+field+"=1 WHERE id=?", f.a.Bot.ID)
	}
}

func TestWebhookAtomicFailures(t *testing.T) {
	for name, ddl := range map[string]string{
		// 确认消息、变更和附件已同事务写入，再于回执前注入失败。
		"beforeReceipt": `CREATE TRIGGER fault BEFORE INSERT ON idempotency
			WHEN EXISTS(SELECT 1 FROM messages m JOIN changes c ON c.change_seq=m.created_change_seq
				JOIN message_attachments a ON a.message_id=m.id WHERE m.id=NEW.message_id)
			BEGIN SELECT RAISE(ABORT,'webhook before receipt');END`,
		"receipt": `CREATE TRIGGER fault BEFORE INSERT ON idempotency BEGIN SELECT RAISE(IGNORE);END`,
		"buttons": `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN UPDATE messages SET buttons_json='[]';END`,
		"receive": `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN UPDATE bots SET can_receive=0;END`,
		"rotate":  `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN UPDATE bot_credentials SET generation=generation+1;END`,
		"commit":  `CREATE TABLE parent(id PRIMARY KEY);CREATE TABLE child(id REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN INSERT INTO child VALUES(1);END`,
	} {
		t.Run(name, func(t *testing.T) {
			f := setupMessages(t)
			id := webhookIdentity(t, f, f.a.WebhookKey.Key)
			in := webhookRequest()
			in.Attachments = []AttachmentReference{readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")}
			execMessages(t, f.s, ddl)
			before := editSnapshot(t, f.other)
			called := false
			r := NewWithFirstCreate(f.s, func(context.Context, *sql.Tx, Created) error {
				called = true
				return errors.New("Webhook 不应触发首次创建回调")
			})
			out, err := r.CreateIdempotentApplication(messageContext, id, idemKey, in, f.input().PushTargets)
			if called || err == nil || !reflect.DeepEqual(out, Created{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatal("未彻底回滚", err, called)
			}
			if name == "beforeReceipt" && !strings.Contains(err.Error(), "webhook before receipt") {
				t.Fatal("未触发回执前故障", err)
			}
		})
	}
}
