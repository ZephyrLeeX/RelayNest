package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/delivery"
	"relaynest/server/internal/health"
	"relaynest/server/internal/httpapi"
)

const claimPath = "/api/v1/bot/events/claim"
const claimNow = `{"consumer_id":"one","wait_seconds":0}`

type claimReply struct {
	status int
	header http.Header
	raw    []byte
	err    error
}

func claimRequest(ctx context.Context, s *httptest.Server, token, body string) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, "POST", s.URL+claimPath, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r, nil
}

func postClaim(ctx context.Context, s *httptest.Server, token, body string) claimReply {
	r, err := claimRequest(ctx, s, token, body)
	if err != nil {
		return claimReply{err: err}
	}
	resp, err := s.Client().Do(r)
	if err != nil {
		return claimReply{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return claimReply{resp.StatusCode, resp.Header, raw, err}
}

func (r claimReply) checkError(t *testing.T, status int, code string) {
	t.Helper()
	var out struct {
		Error struct {
			Code      string
			RequestID string `json:"request_id"`
			Retryable bool
		}
	}
	if r.err != nil || r.status != status || r.header.Get("Cache-Control") != "no-store" || json.Unmarshal(r.raw, &out) != nil || out.Error.Code != code || out.Error.RequestID == "" || out.Error.Retryable != (status == 429 || status == 503) || strings.Contains(string(r.raw), "lease_token") || strings.Contains(string(r.raw), "fault") {
		t.Fatalf("领取错误响应 %d %s，期望 %d %s", r.status, out.Error.Code, status, code)
	}
}

type claimItem struct {
	DeliveryID string `json:"delivery_id"`
	EventID    string `json:"event_id"`
	Attempt    int
	Generation string    `json:"retry_generation"`
	Token      string    `json:"lease_token"`
	Until      time.Time `json:"lease_until"`
	Event      json.RawMessage
}

func (r claimReply) items(t *testing.T) []claimItem {
	t.Helper()
	var out struct{ Deliveries []claimItem }
	d := json.NewDecoder(strings.NewReader(string(r.raw)))
	d.DisallowUnknownFields()
	if r.err != nil || r.status != 200 || r.header.Get("Cache-Control") != "no-store" || d.Decode(&out) != nil || out.Deliveries == nil {
		t.Fatalf("领取响应无效，状态 %d", r.status)
	}
	for _, v := range out.Deliveries {
		if v.DeliveryID == "" || v.EventID == "" || v.Token == "" || v.Generation != "0" || v.Attempt < 1 || v.Until.Location() != time.UTC || len(v.Event) == 0 {
			t.Fatal("投递字段缺失或格式错误")
		}
	}
	return out.Deliveries
}

func enqueueClaim(t *testing.T, f *botHTTPFixture, id string) {
	t.Helper()
	if status, _, _ := clientMessageRequest(f, id, id, clientMessageBody); status != 201 {
		t.Fatalf("管理员消息入队失败 %d", status)
	}
}

func TestAssembledClaimIdentityAndStorage(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	token := b.APIToken.Token
	for _, invalid := range []string{"", f.web.Token, f.android.Token, b.WebhookKey.Key} {
		postClaim(t.Context(), f.server, invalid, claimNow).checkError(t, 401, "AUTHENTICATION_REQUIRED")
	}
	f.sql("UPDATE bots SET can_receive=0")
	postClaim(t.Context(), f.server, token, claimNow).checkError(t, 403, "BOT_CAPABILITY_REQUIRED")
	f.sql("UPDATE bots SET enabled=0")
	postClaim(t.Context(), f.server, token, claimNow).checkError(t, 409, "BOT_DISABLED")
	f.sql("UPDATE bots SET enabled=1,can_receive=1,can_send=0")
	enqueueClaim(t, f, b.Bot.ID)
	f.sql(`CREATE TRIGGER claim_fault BEFORE UPDATE ON deliveries BEGIN SELECT RAISE(ABORT,'fault'); END`)
	postClaim(t.Context(), f.server, token, claimNow).checkError(t, 503, "SERVICE_UNAVAILABLE")
	f.sql("DROP TRIGGER claim_fault")
	if got := postClaim(t.Context(), f.server, token, claimNow).items(t); len(got) != 1 || got[0].Attempt != 1 {
		t.Fatal("领取故障未回滚或仅接收身份被拒绝")
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	postClaim(t.Context(), f.server, token, claimNow).checkError(t, 503, "SERVICE_UNAVAILABLE")
}

func TestAssembledClaimMixed(t *testing.T) {
	f, b, body := callbackSetup(t)
	cb := callbackSuccess(t, f, b.Bot.ID, patchEditKey, body, f.android.Token)
	enqueueClaim(t, f, b.Bot.ID)
	other, _, err := bots.New(f.store).Create(t.Context(), bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	enqueueClaim(t, f, other.Bot.ID)
	now := time.Now()
	got := postClaim(t.Context(), f.server, b.APIToken.Token, strings.Repeat(" ", 262144-len(claimNow))+claimNow).items(t)
	if len(got) != 2 || got[0].EventID != cb.EventID || got[0].DeliveryID != cb.DeliveryID || got[0].Token == got[1].Token {
		t.Fatal("混合批次顺序或隔离有误")
	}
	for i, item := range got {
		digest := sha256.Sum256([]byte(item.Token))
		if item.Attempt != 1 || item.Until.Before(now.Add(120*time.Second)) || item.Until.After(time.Now().Add(120*time.Second)) ||
			alertCreateCount(t, f, `SELECT count(*) FROM deliveries WHERE delivery_id=? AND event_id=? AND bot_id=? AND lease_token_hash=? AND lease_consumer_id='one' AND payload_json=? AND json_extract(payload_json,'$.type')=?`, item.DeliveryID, item.EventID, b.Bot.ID, digest[:], string(item.Event), []string{"button.callback", "message.created"}[i]) != 1 {
			t.Fatal("事件快照或租约不符")
		}
	}
	if len(postClaim(t.Context(), f.server, b.APIToken.Token, claimNow).items(t)) != 0 || len(postClaim(t.Context(), f.server, other.APIToken.Token, claimNow).items(t)) != 1 {
		t.Fatal("Bot 之间未隔离")
	}
}

func awaitClaim(t *testing.T, ch <-chan claimReply) claimReply {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("等待领取响应超时")
		return claimReply{}
	}
}

// 以第三个请求收到 429 为同步点，确保两个等待名额已实际占用。
func fillClaimWaiters(t *testing.T, f *botHTTPFixture, token, body string) (<-chan claimReply, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ch := make(chan claimReply, 3)
	for range 3 {
		go func() { ch <- postClaim(ctx, f.server, token, body) }()
	}
	awaitClaim(t, ch).checkError(t, 429, "RATE_LIMITED")
	return ch, cancel
}

func TestAssembledClaimWaitAndCancel(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	other, _, err := bots.New(f.store).Create(t.Context(), bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	ch, cancel := fillClaimWaiters(t, f, b.APIToken.Token, `{"consumer_id":"one"}`)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := f.store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, "UPDATE bots SET enabled=enabled"); return err }); err != nil {
		t.Fatal(err)
	}
	enqueueClaim(t, f, other.Bot.ID)
	if len(postClaim(t.Context(), f.server, other.APIToken.Token, `{"consumer_id":"one"}`).items(t)) != 1 || len(postClaim(t.Context(), f.server, b.APIToken.Token, claimNow).items(t)) != 0 {
		t.Fatal("名额限制影响其他 Bot 或即时领取")
	}
	cancel()
	for range 2 {
		if !errors.Is(awaitClaim(t, ch).err, context.Canceled) {
			t.Fatal("客户端未取消等待")
		}
	}
	// 取消在服务端异步传播，确认名额释放后才重新等待。
	deadline := time.Now().Add(3 * time.Second)
	for {
		r := postClaim(t.Context(), f.server, b.APIToken.Token, `{"consumer_id":"two","wait_seconds":1}`)
		if r.status != 429 || time.Now().After(deadline) {
			if len(r.items(t)) != 0 {
				t.Fatal("空队列超时结果非空")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAssembledClaimRecheck(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	for _, tc := range []struct {
		change string
		status int
		code   string
	}{
		{"UPDATE bots SET enabled=0", 409, "BOT_DISABLED"},
		{"UPDATE bots SET can_receive=0", 403, "BOT_CAPABILITY_REQUIRED"},
		{"", 401, "AUTHENTICATION_REQUIRED"},
	} {
		f.sql("UPDATE bots SET enabled=1,can_receive=1")
		ch, _ := fillClaimWaiters(t, f, b.APIToken.Token, `{"consumer_id":"one"}`)
		if tc.change != "" {
			f.sql(tc.change)
		} else if _, _, err := bots.New(f.store).RotateAPIToken(t.Context(), b.Bot.ID); err != nil {
			t.Fatal(err)
		}
		delivery.NewPoller(f.store).Wake(b.Bot.ID)
		for range 2 {
			awaitClaim(t, ch).checkError(t, tc.status, tc.code)
		}
	}
}

func TestAssembledClaimFinalScan(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	enqueueClaim(t, f, b.Bot.ID)
	// 先将事件排到未来，随后直接更新 SQLite，确保即使生产入队接入 Wake 仍覆盖丢提示。
	f.sql("UPDATE deliveries SET next_attempt_at=?", time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano))
	start := time.Now()
	ch, _ := fillClaimWaiters(t, f, b.APIToken.Token, `{"consumer_id":"one","wait_seconds":1}`)
	// 不发唤醒提示。等待时间短于周期扫描间隔，末查应捞到新事件且只有一个消费者获得。
	time.Sleep(100 * time.Millisecond)
	f.sql("UPDATE deliveries SET next_attempt_at=?", start.UTC().Format(time.RFC3339Nano))
	first := awaitClaim(t, ch).items(t)
	if time.Since(start) < time.Second || len(first)+len(awaitClaim(t, ch).items(t)) != 1 {
		t.Fatal("超时末查未独占领取")
	}
}

func TestAssembledClaimPeriodicScan(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	enqueueClaim(t, f, b.Bot.ID)
	// 首查尚未到期，不发送提示，周期复查应早于默认 25 秒超时。
	f.sql("UPDATE deliveries SET next_attempt_at=?", time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	got := postClaim(ctx, f.server, b.APIToken.Token, `{"consumer_id":"one"}`).items(t)
	if len(got) != 1 || time.Since(start) < time.Second {
		t.Fatal("丢提示后未按期领取")
	}
}

func reopenClaimServer(t *testing.T, path string) *httptest.Server {
	t.Helper()
	store, h, err := authenticationDependencies(t.Context(), path, "https://relay.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewTLSServer(httpapi.New(health.New(nil), h))
	t.Cleanup(func() { s.Close(); store.Close() })
	return s
}

func TestAssembledClaimConcurrentStores(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	other := reopenClaimServer(t, f.databasePath)
	enqueueClaim(t, f, b.Bot.ID)
	start := make(chan struct{})
	ch := make(chan claimReply, 2)
	for s, body := range map[*httptest.Server]string{f.server: claimNow, other: `{"consumer_id":"two","wait_seconds":0}`} {
		go func() { <-start; ch <- postClaim(t.Context(), s, b.APIToken.Token, body) }()
	}
	close(start)
	if len(awaitClaim(t, ch).items(t))+len(awaitClaim(t, ch).items(t)) != 1 || alertCreateCount(t, f, "SELECT count(*) FROM deliveries WHERE state='leased' AND state_version=2") != 1 {
		t.Fatal("双 Store 未互斥领取")
	}
}

func TestAssembledClaimDisconnectRecovery(t *testing.T) {
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	enqueueClaim(t, f, b.Bot.ID)
	token := b.APIToken.Token
	// 从 SQLite 确认已提交后断开 TLS，不读取首次响应或令牌。
	transport := f.server.Client().Transport.(*http.Transport)
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", strings.TrimPrefix(f.server.URL, "https://"), transport.TLSClientConfig.Clone())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req, err := claimRequest(t.Context(), f.server, token, claimNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for alertCreateCount(t, f, "SELECT count(*) FROM deliveries WHERE state='leased'") != 1 {
		if time.Now().After(deadline) {
			t.Fatal("领取未提交")
		}
		time.Sleep(time.Millisecond)
	}
	conn.Close()
	var deliveryID, eventID string
	var oldHash []byte
	if err := f.store.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT delivery_id,event_id,lease_token_hash FROM deliveries WHERE state='leased'").Scan(&deliveryID, &eventID, &oldHash)
	}); err != nil {
		t.Fatal(err)
	}
	if len(oldHash) != sha256.Size || len(postClaim(t.Context(), f.server, token, claimNow).items(t)) != 0 {
		t.Fatal("断链后有效租约被提前重领")
	}
	// 仅平移持久时刻，过期回收、退避及重启后的到期选择都走真实领取事务。
	end := time.Now().UTC()
	const layout = "2006-01-02T15:04:05.000000000Z"
	f.sql("UPDATE deliveries SET lease_started_at=?,lease_until=?", end.Add(-120*time.Second).Format(layout), end.Format(layout))
	if len(postClaim(t.Context(), f.server, token, claimNow).items(t)) != 0 {
		t.Fatal("过期后未退避")
	}
	var due string
	if err := f.store.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT next_attempt_at FROM deliveries WHERE state='retry_wait' AND attempt=1 AND lease_token_hash IS NULL").Scan(&due)
	}); err != nil {
		t.Fatal(err)
	}
	next, err := time.Parse(time.RFC3339Nano, due)
	if err != nil || next.Sub(end) < 4*time.Second || next.Sub(end) > 6*time.Second {
		t.Fatal("退避时间错误")
	}
	f.sql("UPDATE deliveries SET next_attempt_at=?", end.Format(time.RFC3339Nano))
	f.server.Close()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := reopenClaimServer(t, f.databasePath)
	got := postClaim(t.Context(), restarted, token, claimNow).items(t)
	if len(got) != 1 || got[0].DeliveryID != deliveryID || got[0].EventID != eventID || got[0].Attempt != 2 || sha256.Sum256([]byte(got[0].Token)) == [sha256.Size]byte(oldHash) {
		t.Fatal("重启重领未保留稳定标识或未更新租约")
	}
}
