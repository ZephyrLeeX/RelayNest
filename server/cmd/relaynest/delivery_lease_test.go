package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"relaynest/server/internal/bots"
)

// seconds 为零时请求 ACK，非零时请求续约。
func postLease(ctx context.Context, s *httptest.Server, token string, item claimItem, consumer string, seconds int) claimReply {
	operation := "ack"
	body := fmt.Sprintf(`{"consumer_id":%q,"lease_token":%q`, consumer, item.Token)
	if seconds != 0 {
		operation = "renew"
		body += fmt.Sprintf(`,"extend_seconds":%d`, seconds)
	}
	r, err := claimRequest(ctx, s, token, body+"}")
	if err != nil {
		return claimReply{err: err}
	}
	r.URL.Path = "/api/v1/bot/deliveries/" + item.DeliveryID + "/" + operation
	resp, err := s.Client().Do(r)
	if err != nil {
		return claimReply{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return claimReply{resp.StatusCode, resp.Header, raw, err}
}

func leaseReceipt(t *testing.T, r claimReply, item claimItem, until time.Time) {
	t.Helper()
	var fields map[string]json.RawMessage
	var out struct {
		DeliveryID string    `json:"delivery_id"`
		EventID    string    `json:"event_id"`
		State      string    `json:"state"`
		AckedAt    time.Time `json:"acked_at"`
		Until      time.Time `json:"lease_until"`
	}
	if r.err != nil || r.status != 200 || r.header.Get("Cache-Control") != "no-store" || r.header.Get("Content-Type") != "application/json" || json.Unmarshal(r.raw, &fields) != nil || json.Unmarshal(r.raw, &out) != nil || out.DeliveryID != item.DeliveryID {
		t.Fatalf("租约回执无效，状态 %d", r.status)
	}
	if until.IsZero() {
		if len(fields) != 4 || out.EventID != item.EventID || out.State != "acked" || out.AckedAt.IsZero() || out.AckedAt.Location() != time.UTC {
			t.Fatal("ACK 回执字段错误")
		}
	} else if len(fields) != 2 || out.Until != until {
		t.Fatal("续约回执错误")
	}
}

func oneLease(t *testing.T, s *httptest.Server, token string) claimItem {
	t.Helper()
	items := postClaim(t.Context(), s, token, claimNow).items(t)
	if len(items) != 1 {
		t.Fatalf("预期一条领取，得到 %d", len(items))
	}
	return items[0]
}

func TestDeliveryLeaseAuthorization(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	ctx := t.Context()
	repo := bots.New(f.store)
	other, _, err := repo.Create(ctx, bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	token := b.APIToken.Token
	enqueueClaim(t, f, b.Bot.ID)
	item := oneLease(t, f.server, token)
	for _, seconds := range []int{0, 1} {
		for _, bad := range []string{"", f.android.Token, f.web.Token, b.WebhookKey.Key} {
			postLease(ctx, f.server, bad, item, "one", seconds).checkError(t, 401, "AUTHENTICATION_REQUIRED")
		}
		postLease(ctx, f.server, other.APIToken.Token, item, "one", seconds).checkError(t, 404, "RESOURCE_NOT_FOUND")
		postLease(ctx, f.server, token, item, "two", seconds).checkError(t, 409, "LEASE_CONFLICT")
		wrong := item
		wrong.Token += "x"
		postLease(ctx, f.server, token, wrong, "one", seconds).checkError(t, 409, "LEASE_CONFLICT")
		wrong.DeliveryID = "invalid"
		postLease(ctx, f.server, token, wrong, "one", seconds).checkError(t, 422, "VALIDATION_FAILED")
	}
	f.sql("UPDATE deliveries SET lease_credential_generation=lease_credential_generation+1")
	for _, seconds := range []int{0, 1} {
		postLease(ctx, f.server, token, item, "one", seconds).checkError(t, 409, "LEASE_CONFLICT")
	}
	f.sql("UPDATE deliveries SET lease_credential_generation=lease_credential_generation-1")
	leaseReceipt(t, postLease(ctx, f.server, token, item, "one", 0), item, time.Time{})
	for _, seconds := range []int{0, 1} {
		postLease(ctx, f.server, token, item, "two", seconds).checkError(t, 409, "LEASE_CONFLICT")
		f.sql("UPDATE bots SET can_receive=0 WHERE id=?", b.Bot.ID)
		postLease(ctx, f.server, token, item, "one", seconds).checkError(t, 403, "BOT_CAPABILITY_REQUIRED")
		f.sql("UPDATE bots SET enabled=0 WHERE id=?", b.Bot.ID)
		postLease(ctx, f.server, token, item, "one", seconds).checkError(t, 409, "BOT_DISABLED")
		f.sql("UPDATE bots SET enabled=1,can_receive=1 WHERE id=?", b.Bot.ID)
	}
	next, _, err := repo.RotateAPIToken(ctx, b.Bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int{0, 1} {
		postLease(ctx, f.server, token, item, "one", seconds).checkError(t, 401, "AUTHENTICATION_REQUIRED")
		postLease(ctx, f.server, next.Token, item, "one", seconds).checkError(t, 409, "LEASE_CONFLICT")
	}
}

func TestDeliveryLeaseDeletedBot(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	ctx := t.Context()
	token := b.APIToken.Token
	enqueueClaim(t, f, b.Bot.ID)
	item := oneLease(t, f.server, token)
	leaseReceipt(t, postLease(ctx, f.server, token, item, "one", 0), item, time.Time{})
	if _, err := bots.New(f.store).Delete(ctx, b.Bot.ID, bots.DeleteRequest{ConfirmName: b.Bot.Name, ExpectedVersion: b.Bot.Version}); err != nil {
		t.Fatal(err)
	}
	postLease(ctx, f.server, token, item, "one", 0).checkError(t, 401, "AUTHENTICATION_REQUIRED")
}

func TestDeliveryLeaseExpirationAndReplay(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	ctx := t.Context()
	token := b.APIToken.Token
	enqueueClaim(t, f, b.Bot.ID)
	old := oneLease(t, f.server, token)
	// 仅平移持久租约时刻，过期和退避均由真实领取路径处理。
	f.sql("UPDATE deliveries SET lease_started_at='2000-01-01T00:00:00.000000000Z',lease_until='2000-01-01T00:02:00.000000000Z'")
	for _, seconds := range []int{0, 1} {
		postLease(ctx, f.server, token, old, "one", seconds).checkError(t, 409, "LEASE_CONFLICT")
	}
	item := oneLease(t, f.server, token)
	if old.DeliveryID != item.DeliveryID || old.EventID != item.EventID || old.Token == item.Token || item.Attempt != 2 {
		t.Fatal("过期重领身份错误")
	}
	for _, seconds := range []int{0, 1} {
		postLease(ctx, f.server, token, old, "one", seconds).checkError(t, 409, "LEASE_CONFLICT")
	}
	first := postLease(ctx, f.server, token, item, "one", 0)
	leaseReceipt(t, first, item, time.Time{})
	postLease(ctx, f.server, token, old, "one", 0).checkError(t, 409, "LEASE_CONFLICT")
	postLease(ctx, f.server, token, item, "one", 1).checkError(t, 409, "LEASE_CONFLICT")
	f.server.Close()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := reopenClaimServer(t, f.databasePath)
	replay := postLease(ctx, restarted, token, item, "one", 0)
	leaseReceipt(t, replay, item, time.Time{})
	if !bytes.Equal(first.raw, replay.raw) || len(postClaim(ctx, restarted, token, claimNow).items(t)) != 0 {
		t.Fatal("重启重放改变回执或重复入队")
	}
}

func TestDeliveryLeaseConcurrentStores(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	token := b.APIToken.Token
	ctx := t.Context()
	other := reopenClaimServer(t, f.databasePath)
	enqueueClaim(t, f, b.Bot.ID)
	item := oneLease(t, f.server, token)
	for i := 1; i <= 3; i++ {
		leaseReceipt(t, postLease(ctx, other, token, item, "one", 120), item, item.Until.Add(time.Duration(i)*120*time.Second))
	}
	race := func(seconds int) (claimReply, claimReply) {
		start := make(chan struct{})
		replies := make(chan claimReply, 2)
		for _, s := range []*httptest.Server{f.server, other} {
			go func() { <-start; replies <- postLease(ctx, s, token, item, "one", seconds) }()
		}
		close(start)
		return awaitClaim(t, replies), awaitClaim(t, replies)
	}
	// 最后 120 秒预算只允许一个提交，两次 ACK 则必须返回同一回执。
	a, c := race(120)
	if a.status != 200 {
		a, c = c, a
	}
	leaseReceipt(t, a, item, item.Until.Add(480*time.Second))
	c.checkError(t, 409, "LEASE_LIMIT_EXCEEDED")
	postLease(ctx, f.server, token, item, "one", 1).checkError(t, 409, "LEASE_LIMIT_EXCEEDED")
	a, c = race(0)
	leaseReceipt(t, a, item, time.Time{})
	leaseReceipt(t, c, item, time.Time{})
	if !bytes.Equal(a.raw, c.raw) || alertCreateCount(t, f, "SELECT count(*) FROM deliveries WHERE state='acked' AND state_version=7 AND attempt=0") != 1 ||
		alertCreateCount(t, f, "SELECT count(*) FROM changes WHERE entity_id=? AND revision>=3", item.DeliveryID) != 5 {
		t.Fatal("续约或 ACK 并发状态错误")
	}
}

func TestDeliveryLeaseAttachmentsAndRollback(t *testing.T) {
	d := downloadHTTP(t)
	f := d.botHTTPFixture
	token := d.bot.APIToken.Token
	ctx := t.Context()
	body := fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":"file"}]`, d.id)
	status, raw, h := referenceRequest(f, d.bot, false, patchEditKey, body+"}")
	assertBotResponse(t, status, 201, raw, h)
	m := assertHistoryMessage(t, raw)
	status, raw, h = patchEdit(t, f, m.ID, patchEditKey, token, body+`,"expected_revision":1,"buttons":[[{"id":"go","label":"确认","callback_data":"ok"}]]}`)
	assertPatchEditMessage(t, status, raw, h)
	cb := callbackSuccess(t, f, d.bot.Bot.ID, patchEditKey, fmt.Sprintf(`{"message_id":%q,"message_revision":2,"button_id":"go"}`, m.ID), f.android.Token)
	f.sql("UPDATE bots SET can_send=0")
	callback := oneLease(t, f.server, token)
	if callback.EventID != cb.EventID {
		t.Fatal("未领取回调")
	}
	d.get(token, nil, 404, "RESOURCE_NOT_FOUND")
	status, raw, h = referenceRequest(f, d.bot, true, patchEditOtherKey, body+"}")
	assertBotResponse(t, status, 201, raw, h)
	ordinary := oneLease(t, f.server, token)
	d.get(token, nil, 200, downloadBytes)
	checkRefs := func(delivery, interaction int64) {
		t.Helper()
		if alertCreateCount(t, f, "SELECT count(*) FROM delivery_attachments WHERE attachment_id=?", d.id) != delivery ||
			alertCreateCount(t, f, "SELECT count(*) FROM interaction_events WHERE event_id=?", cb.EventID) != interaction ||
			alertCreateCount(t, f, "SELECT count(*) FROM interaction_attachments WHERE attachment_id=?", d.id) != interaction ||
			alertCreateCount(t, f, "SELECT count(*) FROM message_attachments WHERE attachment_id=?", d.id) != 2 {
			t.Fatal("投递保护或消息当前引用错误")
		}
	}
	checkRefs(1, 1)
	// 在删除保护之后让 changes 失败，验证无成功响应且整笔事务回滚。
	f.sql("CREATE TRIGGER lease_fault BEFORE INSERT ON changes BEGIN SELECT RAISE(ABORT,'fault'); END")
	for _, item := range []claimItem{ordinary, callback} {
		for _, seconds := range []int{0, 1} {
			postLease(ctx, f.server, token, item, "one", seconds).checkError(t, 503, "SERVICE_UNAVAILABLE")
		}
	}
	checkRefs(1, 1)
	d.get(token, nil, 200, downloadBytes)
	f.sql("DROP TRIGGER lease_fault")
	leaseReceipt(t, postLease(ctx, f.server, token, ordinary, "one", 1), ordinary, ordinary.Until.Add(time.Second))
	leaseReceipt(t, postLease(ctx, f.server, token, ordinary, "one", 0), ordinary, time.Time{})
	checkRefs(0, 1)
	d.get(token, nil, 404, "RESOURCE_NOT_FOUND")
	leaseReceipt(t, postLease(ctx, f.server, token, callback, "one", 0), callback, time.Time{})
	checkRefs(0, 0)
	d.get(token, nil, 404, "RESOURCE_NOT_FOUND")
	d.get(f.android.Token, nil, 200, downloadBytes)
}
