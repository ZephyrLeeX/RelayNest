package messages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/storage"
)

type clicker struct {
	repo      *Repository
	sessionID string
}

func androidClicker(t *testing.T, s *storage.Store, device string) clicker {
	t.Helper()
	execMessages(t, s, `INSERT INTO sessions VALUES(?,randomblob(32),1,'android',?,'phone',4000000000000000000,4100000000000000000,0)`, device, device)
	return clicker{New(s), device}
}

func (c clicker) click(ctx context.Context, bot, key string, in CallbackRequest) (CallbackReceipt, error) {
	var out CallbackReceipt
	err := c.repo.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = c.repo.CreateCallbackTx(ctx, tx, c.sessionID, bot, key, in)
		return err
	})
	if err != nil {
		return CallbackReceipt{}, err
	}
	return out, nil
}

const rawCallback = " \t原样\x00\n<&>  "

func callbackSeed(t *testing.T) (*fixture, clicker, CallbackRequest, EditApplicationInput) {
	t.Helper()
	f := setupMessages(t)
	_, edit := editSeed(t, f)
	ref := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
	value, empty, url := rawCallback, "", "https://example.org"
	edit.Buttons = [][]Button{{{ID: "A", Label: "显示", CallbackData: &value}, {ID: "B", Label: "空", CallbackData: &empty}, {ID: "C", Label: "链接", URL: &url}}}
	if _, err := f.r.EditIdempotentApplication(t.Context(), f.identity, idemKey, fullEditInput(edit, ref)); err != nil {
		t.Fatal(err)
	}
	edit.ExpectedRevision = 2
	edit.Buttons = nil
	return f, androidClicker(t, f.s, editFileID), CallbackRequest{edit.MessageID, 2, "A"}, fullEditInput(edit)
}

func callbackEvent(t *testing.T, s *storage.Store, receipt CallbackReceipt) callbackDeliveryEvent {
	t.Helper()
	var payload string
	err := s.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT d.payload_json FROM deliveries d
 JOIN interaction_events i ON i.event_id=d.event_id AND i.bot_id=d.bot_id
 JOIN changes c ON c.change_seq=d.enqueue_seq AND c.type='delivery.upsert' AND c.entity_id=d.delivery_id
 WHERE d.delivery_id=? AND d.event_id=? AND d.state='pending' AND d.attempt=0 AND d.state_version=1
 AND i.callback_data=? AND i.message_revision=? AND i.button_id=? AND i.message_id=?`,
			receipt.DeliveryID, receipt.EventID, receipt.CallbackData, receipt.MessageRevision, receipt.ButtonID, receipt.MessageID).Scan(&payload)
	})
	if err != nil {
		t.Fatal(err)
	}
	var event callbackDeliveryEvent
	var fields map[string]any
	if json.Unmarshal([]byte(payload), &event) != nil || json.Unmarshal([]byte(payload), &fields) != nil || len(fields) != 8 ||
		event.Type != "button.callback" || event.CallbackRequest != receipt.CallbackRequest || event.CallbackData != receipt.CallbackData ||
		event.CreatedAt != receipt.CreatedAt || !idempotency.ValidKey(event.AdministratorID) {
		t.Fatal("投递快照不完整")
	}
	return event
}

func TestCallbackSnapshotReplayAndProtection(t *testing.T) {
	f, c, in, edit := callbackSeed(t)
	ctx, bot := t.Context(), f.a.Bot.ID
	before := editSnapshot(t, f.other)
	first, err := c.click(ctx, strings.ToUpper(bot), idemKey, in)
	if err != nil || first.CallbackData != rawCallback {
		t.Fatal("点击失败", err)
	}
	event := callbackEvent(t, f.other, first)
	if event.DeviceID != editFileID {
		t.Fatal("来源设备错误")
	}
	after := editSnapshot(t, f.other)
	for table, rows := range before {
		switch table {
		case "administrator_identity", "interaction_events", "interaction_attachments", "deliveries", "changes", "idempotency":
			if len(after[table]) != len(rows)+1 {
				t.Fatal(table)
			}
		case "sqlite_sequence", "sessions":
		default:
			if !reflect.DeepEqual(rows, after[table]) {
				t.Fatal(table)
			}
		}
	}
	empty := in
	empty.ButtonID = "B"
	second, err := c.click(ctx, bot, editSecondKey, empty)
	if err != nil || second.CallbackData != "" || second.EventID == first.EventID {
		t.Fatal("空串回调错误", err)
	}
	if _, err = f.r.EditIdempotentApplication(ctx, f.identity, editSecondKey, edit); err != nil {
		t.Fatal(err)
	}
	if err = f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.other.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.Open(ctx, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	other := androidClicker(t, reopened, editOtherID)
	in.MessageID = strings.ToUpper(in.MessageID)
	got, err := other.click(ctx, bot, strings.ToUpper(idemKey), in)
	if err != nil || got != first || callbackEvent(t, reopened, got) != event {
		t.Fatal("编辑后跨设备重放失败", err)
	}
	if _, err = other.click(ctx, bot, editOtherID, in); !errors.Is(err, ErrButtonStale) {
		t.Fatal(err)
	}
	if len(editSnapshot(t, reopened)["interaction_attachments"]) != 2 {
		t.Fatal("编辑丢失保护")
	}
	for _, q := range []string{"DELETE FROM messages", "DELETE FROM attachments", "UPDATE interaction_events SET callback_data='x'", "DELETE FROM interaction_events", "UPDATE deliveries SET payload_json='{}'"} {
		if err = reopened.Write(ctx, func(tx *sql.Tx) error { _, e := tx.Exec(q); return e }); err == nil {
			t.Fatal("未保护", q)
		}
	}
	execMessages(t, reopened, "DELETE FROM bots WHERE id=?", bot)
	snapshot := editSnapshot(t, reopened)
	if len(snapshot["interaction_events"])+len(snapshot["deliveries"])+len(snapshot["interaction_attachments"]) != 0 {
		t.Fatal("永久删除时未级联")
	}
}

func TestCallbackAuthorizationAndStaleness(t *testing.T) {
	f, c, in, _ := callbackSeed(t)
	ctx, bot := t.Context(), f.a.Bot.ID
	if _, err := c.click(ctx, bot, idemKey, in); err != nil {
		t.Fatal(err)
	}
	fail := func(target, key string, request CallbackRequest, want error) {
		t.Helper()
		before := editSnapshot(t, f.other)
		got, err := c.click(ctx, target, key, request)
		if got != (CallbackReceipt{}) || !errors.Is(err, want) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
			t.Fatal(want, err)
		}
	}
	for _, bad := range []CallbackRequest{{in.MessageID, 1, "A"}, {in.MessageID, 2, "C"}, {in.MessageID, 2, "a"}} {
		fail(bot, editSecondKey, bad, ErrButtonStale)
		fail(bot, idemKey, bad, idempotency.ErrConflict)
	}
	fail(bot, idemKey, CallbackRequest{editImageID, 2, "A"}, idempotency.ErrConflict)
	fail(f.bbot.Bot.ID, idemKey, in, idempotency.ErrConflict)
	fail(f.bbot.Bot.ID, editSecondKey, in, ErrHistoryNotFound)
	fail(editImageID, editSecondKey, in, bots.ErrNotFound)
	fail(bot, "bad", in, ErrInvalid)
	execMessages(t, f.s, "UPDATE bots SET enabled=0")
	fail(bot, idemKey, in, ErrBotDisabled)
	execMessages(t, f.s, "UPDATE bots SET enabled=1,can_receive=0")
	fail(bot, idemKey, in, bots.ErrForbidden)
	execMessages(t, f.s, "UPDATE bots SET can_receive=1")
	c.sessionID = editOtherID
	fail(bot, idemKey, in, ErrCallbackSession)
	c.sessionID = editFileID
	execMessages(t, f.s, "UPDATE sessions SET client_type='web'")
	fail(bot, idemKey, in, ErrCallbackSession)
	execMessages(t, f.s, "UPDATE sessions SET client_type='android',idle_expires_at=1")
	fail(bot, idemKey, in, ErrCallbackSession)
	execMessages(t, f.s, "UPDATE sessions SET idle_expires_at=absolute_expires_at")
	execMessages(t, f.s, "UPDATE sessions SET revoked=1")
	fail(bot, idemKey, in, ErrCallbackSession)
}

func TestCallbackTwoStores(t *testing.T) {
	f, c, in, edit := callbackSeed(t)
	ctx, bot := t.Context(), f.a.Bot.ID
	other := androidClicker(t, f.other, editOtherID)
	var wg sync.WaitGroup
	start := make(chan struct{})
	var out [2]CallbackReceipt
	var errs [2]error
	for i, actor := range []clicker{c, other} {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; out[i], errs[i] = actor.click(ctx, bot, idemKey, in) }()
	}
	close(start)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || out[0] != out[1] || len(editSnapshot(t, f.s)["interaction_events"]) != 1 {
		t.Fatal(errs)
	}
	first := callbackEvent(t, f.s, out[0])
	next, err := other.click(ctx, bot, editSecondKey, in)
	if err != nil || next.EventID == out[0].EventID || next.DeliveryID == out[0].DeliveryID || callbackEvent(t, f.s, next).AdministratorID != first.AdministratorID {
		t.Fatal("新点击未生成独立事件", err)
	}
	start = make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		_, errs[0] = other.repo.EditIdempotentApplication(ctx, f.identity, editSecondKey, edit)
	}()
	close(start)
	raced, err := c.click(ctx, bot, editOtherID, in)
	wg.Wait()
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	count := 2
	if err == nil {
		count++
		if callbackEvent(t, f.s, raced).CallbackData != rawCallback {
			t.Fatal("并发编辑污染快照")
		}
	} else if !errors.Is(err, ErrButtonStale) || raced != (CallbackReceipt{}) {
		t.Fatal(err)
	}
	if len(editSnapshot(t, f.s)["interaction_events"]) != count {
		t.Fatal("竞态写入数错误")
	}
}

func TestCallbackRollback(t *testing.T) {
	faults := map[string]string{
		"commit": `CREATE TABLE parent(id PRIMARY KEY); CREATE TABLE child(id REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN INSERT INTO child VALUES(1);END`,
		"sql":          `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN SELECT RAISE(ABORT,'fault');END`,
		"disabled":     `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN UPDATE bots SET enabled=0;END`,
		"lost-receipt": `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN DELETE FROM idempotency;END`,
		"cancel":       "",
	}
	for _, table := range []string{"administrator_identity", "interaction_events", "interaction_attachments", "deliveries", "changes", "idempotency"} {
		faults[table] = "CREATE TRIGGER fault BEFORE INSERT ON " + table + " BEGIN SELECT RAISE(IGNORE);END"
	}
	for name, ddl := range faults {
		t.Run(name, func(t *testing.T) {
			f, c, in, _ := callbackSeed(t)
			if ddl != "" {
				execMessages(t, f.s, ddl)
			}
			before := editSnapshot(t, f.other)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var complete bool
			err := f.s.Write(ctx, func(tx *sql.Tx) error {
				_, err := c.repo.CreateCallbackTx(ctx, tx, c.sessionID, f.a.Bot.ID, idemKey, in)
				complete = err == nil
				if name == "cancel" {
					cancel()
				}
				return err
			})
			if err == nil || complete != (name == "commit" || name == "cancel") || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatal("未完整回滚", err)
			}
		})
	}
}

func TestCallbackReceiptCorruptionAndExpiry(t *testing.T) {
	f, c, in, _ := callbackSeed(t)
	ctx, bot := t.Context(), f.a.Bot.ID
	if _, err := c.click(ctx, bot, idemKey, in); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sql  string
		want error
	}{
		{`UPDATE idempotency SET result_json=json_remove(result_json,'$.callback_data') WHERE operation='createCallback'`, ErrAffectedRows},
		{`UPDATE idempotency SET result_json=NULL,expired_at='2026-01-01T00:00:00Z' WHERE operation='createCallback'`, idempotency.ErrExpired},
	} {
		execMessages(t, f.s, tc.sql)
		before := editSnapshot(t, f.other)
		if out, err := c.click(ctx, bot, idemKey, in); !errors.Is(err, tc.want) || out != (CallbackReceipt{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
			t.Fatal("无效回执不应重建交互", err)
		}
	}
}
