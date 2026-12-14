package delivery

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

const (
	claimDevice = "21111111-1111-4111-8111-111111111111"
	claimClick  = "31111111-1111-4111-8111-111111111111"
	claimAgain  = "41111111-1111-4111-8111-111111111111"
)

// 由真实写入链路建立交互，再通过另一个 Store 编辑并移除按钮。
func enqueueClick(t *testing.T, f fixture, key, data string) messages.CallbackReceipt {
	t.Helper()
	ctx, bot := t.Context(), f.bot.Bot.ID
	repo := messages.New(f.store)
	m, err := repo.CreateApplication(ctx, f.identity, messages.TextInput{BotID: bot, Format: "plain", Text: "初始"})
	if err != nil {
		t.Fatal(err)
	}
	edit := messages.EditTextButtonsInput{BotID: bot, MessageID: m.Message.ID, ExpectedRevision: 1, Format: "plain", Text: "可点击",
		Buttons: [][]messages.Button{{{ID: "按钮", Label: "显示", CallbackData: &data}}}}
	apply := func(s *storage.Store) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			_, err := messages.New(s).EditApplicationTx(ctx, tx, f.identity, edit)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	apply(f.store)
	var receipt messages.CallbackReceipt
	if err := f.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		receipt, err = repo.CreateCallbackTx(ctx, tx, claimDevice, bot, key, messages.CallbackRequest{MessageID: m.Message.ID, MessageRevision: 2, ButtonID: "按钮"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	edit.ExpectedRevision, edit.Text, edit.Buttons = 2, "已编辑", nil
	apply(f.other)
	return receipt
}

func setupMixed(t *testing.T) fixture {
	t.Helper()
	f := setupClaim(t)
	execClaim(t, f.store, "INSERT INTO administrator VALUES(1,'admin','test',1)")
	execClaim(t, f.store, `INSERT INTO sessions VALUES(?,randomblob(32),1,'android',?,'phone',4000000000000000000,4100000000000000000,0)`, claimDevice, claimDevice)
	return f
}

func TestClaimMixedFIFO(t *testing.T) {
	f := setupMixed(t)
	ctx, bot := t.Context(), f.bot.Bot.ID
	a := enqueue(t, f.store, bot)
	raw := " \t原样\x00\n<&>  "
	b := enqueueClick(t, f, claimClick, raw)
	c := enqueue(t, f.other, bot)
	d := enqueueClick(t, f, claimAgain, "")
	execClaim(t, f.store, "UPDATE sessions SET revoked=1")
	now := d.CreatedAt.Add(time.Second)
	// 入队顺序独立于到期时间，令中间的回调最早到期。
	execClaim(t, f.store, "UPDATE deliveries SET next_attempt_at=? WHERE event_id=?", a.Message.CreatedAt.Add(-time.Second).Format(time.RFC3339Nano), b.EventID)
	got, err := ownedClaim(ctx, f.other, f.identity, "first", 3, now)
	if err != nil || len(got) != 3 || got[0].DeliveryID != a.Delivery.DeliveryID || got[2].DeliveryID != c.Delivery.DeliveryID ||
		!slices.Equal(got[0].Event, a.Delivery.PayloadJSON) || !slices.Equal(got[2].Event, c.Delivery.PayloadJSON) {
		t.Fatalf("混排顺序错误 %d %v", len(got), err)
	}
	for _, s := range []*storage.Store{f.store, f.other} {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := storage.Open(ctx, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	tail, err := ownedClaim(ctx, reopened, f.identity, "second", 100, now)
	if err != nil || len(tail) != 1 {
		t.Fatalf("重启后领取 %d %v", len(tail), err)
	}
	for i, click := range []messages.CallbackReceipt{b, d} {
		l := []Claimed{got[1], tail[0]}[i]
		var payload string
		if err := reopened.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT payload_json FROM deliveries WHERE delivery_id=? AND state='leased' AND state_version=2`, click.DeliveryID).Scan(&payload)
		}); err != nil {
			t.Fatal(err)
		}
		var event struct {
			messages.CallbackRequest
			Data    *string   `json:"callback_data"`
			Device  string    `json:"device_id"`
			Created time.Time `json:"created_at"`
		}
		if l.DeliveryID != click.DeliveryID || l.EventID != click.EventID || string(l.Event) != payload || json.Unmarshal(l.Event, &event) != nil ||
			event.CallbackRequest != click.CallbackRequest || event.Device != claimDevice || event.Created != click.CreatedAt ||
			event.Data == nil || *event.Data != []string{raw, ""}[i] || l.LeaseToken == "" || l.Attempt != 1 || !l.LeaseUntil.Equal(now.Add(initialLease)) {
			t.Fatal("交互快照或租约错误")
		}
	}
}

func TestClaimMixedRace(t *testing.T) {
	f := setupMixed(t)
	b := enqueueClick(t, f, claimClick, "")
	a := enqueue(t, f.store, f.bot.Bot.ID)
	now := a.Message.CreatedAt.Add(time.Second)
	type result struct {
		out []Claimed
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for name, s := range map[string]*storage.Store{"consumer1": f.store, "consumer2": f.other} {
		go func() {
			<-start
			out, err := ownedClaim(t.Context(), s, f.identity, name, 2, now)
			results <- result{out, err}
		}()
	}
	close(start)
	r1, r2 := <-results, <-results
	all := append(r1.out, r2.out...)
	if r1.err != nil || r2.err != nil || len(all) != 2 || len(r1.out) == 1 || all[0].EventID != b.EventID || all[1].EventID != a.Delivery.EventID || all[0].LeaseToken == all[1].LeaseToken {
		t.Fatalf("竞争领取错误 %d/%d %v %v", len(r1.out), len(r2.out), r1.err, r2.err)
	}
}

func TestClaimMixedRejectCorruption(t *testing.T) {
	f := setupMixed(t)
	enqueue(t, f.store, f.bot.Bot.ID)
	b := enqueueClick(t, f, claimClick, "")
	now := b.CreatedAt.Add(time.Second)
	for name, stmt := range map[string]string{
		"missing":       "DELETE FROM interaction_events",
		"bot":           "UPDATE interaction_events SET bot_id='other'",
		"message":       "UPDATE interaction_events SET message_id=event_id",
		"revision":      "UPDATE interaction_events SET message_revision=3",
		"button":        "UPDATE interaction_events SET button_id='other'",
		"data":          "UPDATE interaction_events SET callback_data='other'",
		"administrator": "UPDATE interaction_events SET administrator_id=event_id",
		"device":        "UPDATE interaction_events SET device_id=event_id",
		"time":          "UPDATE interaction_events SET created_at='2001-01-01T00:00:00Z'",
		"extra":         "UPDATE deliveries SET payload_json=json_set(payload_json,'$.extra',1) WHERE event_id IN (SELECT event_id FROM interaction_events)",
		"duplicate":     `UPDATE deliveries SET payload_json=substr(payload_json,1,length(payload_json)-1)||',"callback_data":""}' WHERE event_id IN (SELECT event_id FROM interaction_events)`,
		"null":          "UPDATE deliveries SET payload_json=json_set(payload_json,'$.callback_data',null) WHERE event_id IN (SELECT event_id FROM interaction_events)",
		"absent":        "UPDATE deliveries SET payload_json=json_remove(payload_json,'$.callback_data') WHERE event_id IN (SELECT event_id FROM interaction_events)",
		"message-extra": "UPDATE deliveries SET payload_json=json_set(payload_json,'$.message.extra',1) WHERE json_extract(payload_json,'$.type')='message.created'",
	} {
		t.Run(name, func(t *testing.T) {
			err := f.store.Write(t.Context(), func(tx *sql.Tx) error {
				// 仅在本次必回滚的事务内模拟损坏，包括跨域外键失配。
				if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON; DROP TRIGGER interaction_protected; DROP TRIGGER interaction_immutable; DROP TRIGGER deliveries_snapshot_immutable;` + stmt); err != nil {
					return err
				}
				out, err := ClaimPendingTx(t.Context(), tx, f.identity, "consumer", 2, now)
				if out != nil {
					t.Error("损坏批次泄漏候选")
				}
				return err
			})
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("损坏未被识别 %v", err)
			}
		})
	}
	got, err := ownedClaim(t.Context(), f.other, f.identity, "retry", 2, now)
	if err != nil || len(got) != 2 || got[1].EventID != b.EventID {
		t.Fatalf("回滚后不能完整重领 %d %v", len(got), err)
	}
}

func TestClaimMixedPlan(t *testing.T) {
	f := setupClaim(t)
	if err := f.store.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query("EXPLAIN QUERY PLAN "+pendingQuery, f.bot.Bot.ID, time.Now().UTC().Format(fixedUTC), 1)
		if err != nil {
			return err
		}
		defer rows.Close()
		var plan string
		for rows.Next() {
			var i, p, u int
			var detail string
			if err := rows.Scan(&i, &p, &u, &detail); err != nil {
				return err
			}
			plan += detail + "\n"
		}
		t.Log(plan)
		if !strings.Contains(plan, "USING INDEX deliveries_pending (") || !strings.Contains(plan, "SEARCH e USING INDEX") || strings.Contains(plan, "TEMP B-TREE") {
			t.Error("混排领取未使用 FIFO 或事件索引")
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
}
