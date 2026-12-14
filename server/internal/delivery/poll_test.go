package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/storage"
)

type pollResult struct {
	out     []Claimed
	err     error
	queries int
}

// 等到首查进入写事务，再由同一数据库的写门确认事务退出，不用 sleep 猜测等待状态。
func startPoll(t *testing.T, ctx context.Context, s *storage.Store, id bots.Identity, req ClaimRequest) <-chan pollResult {
	t.Helper()
	p := NewPoller(s)
	start := make(chan struct{})
	done := make(chan pollResult, 1)
	go func() {
		count := 0
		p.now = func() time.Time {
			count++
			if count == 1 {
				close(start)
			}
			return time.Now()
		}
		out, err := p.Claim(ctx, id, req)
		done <- pollResult{out, err, count}
	}()
	check, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-start:
	case <-check.Done():
		t.Fatal("未开始领取")
	}
	if err := s.Write(check, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatalf("等待时无法写入: %v", err)
	}
	return done
}

func takePoll(t *testing.T, done <-chan pollResult) pollResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("等待未及时结束")
		return pollResult{}
	}
}

func checkReleased(t *testing.T, id bots.Identity) {
	t.Helper()
	waiters.Lock()
	defer waiters.Unlock()
	if _, ok := waiters.byBot[id.BotID()]; ok {
		t.Fatal("等待名额未释放")
	}
}

func TestPollWaiterLimitAndCancellation(t *testing.T) {
	f := setupClaim(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := ClaimRequest{ConsumerID: "same"}
	first := startPoll(t, ctx, f.store, f.identity, req)
	second := startPoll(t, ctx, f.other, f.identity, req)
	p := NewPoller(f.store)
	if out, err := p.Claim(ctx, f.identity, req); out != nil || !errors.Is(err, ErrTooManyWaiters) {
		t.Fatalf("第三个等待请求: %v", err)
	}
	req.WaitSeconds = new(0)
	if out, err := p.Claim(ctx, f.identity, req); out == nil || len(out) != 0 || err != nil {
		t.Fatalf("零等待请求: %v", err)
	}
	cancel()
	for _, ch := range []<-chan pollResult{first, second} {
		r := takePoll(t, ch)
		if !errors.Is(r.err, context.Canceled) || r.out != nil {
			t.Fatalf("取消等待: %v", r.err)
		}
	}
	checkReleased(t, f.identity)
}

func TestPollWakeCompetition(t *testing.T) {
	f := setupClaim(t)
	ctx := t.Context()
	a := startPoll(t, ctx, f.store, f.identity, ClaimRequest{ConsumerID: "a", WaitSeconds: new(1)})
	b := startPoll(t, ctx, f.other, f.identity, ClaimRequest{ConsumerID: "b", WaitSeconds: new(1)})
	event := enqueue(t, f.other, f.identity.BotID())
	p := NewPoller(f.store)
	for range 1000 {
		p.Wake(f.identity.BotID())
	}
	ra, rb := takePoll(t, a), takePoll(t, b)
	for _, r := range []pollResult{ra, rb} {
		if r.err != nil || r.out == nil || r.queries < 2 || r.queries > 3 || len(r.out) == 0 && r.queries < 3 {
			t.Fatalf("唤醒或末查错误: %d %v", r.queries, r.err)
		}
	}
	all := append(ra.out, rb.out...)
	if len(all) != 1 || all[0].DeliveryID != event.Delivery.DeliveryID {
		t.Fatal("双 Store 未独占有效租约")
	}
	checkReleased(t, f.identity)
}

func TestPollLostWakeAndDeadline(t *testing.T) {
	for _, seconds := range []int{1, 30} {
		t.Run((time.Duration(seconds) * time.Second).String(), func(t *testing.T) {
			f := setupClaim(t)
			start := time.Now()
			done := startPoll(t, t.Context(), f.store, f.identity, ClaimRequest{ConsumerID: "consumer", WaitSeconds: &seconds})
			event := enqueue(t, f.other, f.identity.BotID())
			r := takePoll(t, done)
			if r.err != nil || r.queries != 2 || len(r.out) != 1 || r.out[0].DeliveryID != event.Delivery.DeliveryID ||
				time.Since(start) < time.Duration(min(seconds, 2))*time.Second {
				t.Fatalf("未在周期复核或末查领取: %d %v", r.queries, r.err)
			}
		})
	}
}

func TestPollAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, stmt string
		want       error
	}{
		{"generation", "UPDATE bot_credentials SET generation=generation+1 WHERE kind='api_token'", bots.ErrUnauthorized},
		{"disabled", "UPDATE bots SET enabled=0", bots.ErrForbidden},
		{"receive", "UPDATE bots SET can_receive=0", bots.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupClaim(t)
			done := startPoll(t, t.Context(), f.store, f.identity, ClaimRequest{ConsumerID: "consumer"})
			enqueue(t, f.other, f.identity.BotID())
			execClaim(t, f.other, tc.stmt)
			NewPoller(f.other).Wake(f.identity.BotID())
			if r := takePoll(t, done); !errors.Is(r.err, tc.want) || r.out != nil {
				t.Fatalf("等待期间授权变化: %v", r.err)
			}
			checkReleased(t, f.identity)
		})
	}
}

func TestPollFinalStorageError(t *testing.T) {
	f := setupClaim(t)
	done := startPoll(t, t.Context(), f.store, f.identity, ClaimRequest{ConsumerID: "consumer", WaitSeconds: new(1)})
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if r := takePoll(t, done); r.err == nil || r.out != nil {
		t.Fatal("末查存储失败被当成空队列")
	}
	checkReleased(t, f.identity)
}

func TestPollCommitFailureAndRestart(t *testing.T) {
	f := setupMixed(t)
	click := enqueueClick(t, f, claimClick, "提交时的参数")
	p := NewPoller(f.store)
	req := ClaimRequest{ConsumerID: "consumer"}
	// 依赖 pending 状态的延迟外键只在 COMMIT 时失败，避免触发额外写入检查。
	execClaim(t, f.other, `CREATE UNIQUE INDEX test_state ON deliveries(delivery_id,state);
		CREATE TABLE child(id TEXT, state TEXT, FOREIGN KEY(id,state) REFERENCES deliveries(delivery_id,state) DEFERRABLE INITIALLY DEFERRED);
		INSERT INTO child SELECT delivery_id,state FROM deliveries`)
	var fk interface{ Code() int }
	if out, err := p.Claim(t.Context(), f.identity, req); !errors.As(err, &fk) || fk.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY || out != nil {
		t.Fatalf("提交失败仍发布租约或未命中延迟约束: %v", err)
	}
	checkReleased(t, f.identity)
	execClaim(t, f.other, "DROP TABLE child; DROP INDEX test_state")
	before, err := p.Claim(t.Context(), f.identity, req)
	if err != nil || len(before) != 1 || before[0].Attempt != 1 || before[0].EventID != click.EventID {
		t.Fatalf("提交失败后恢复: %v", err)
	}
	for _, s := range []*storage.Store{f.store, f.other} {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := storage.Open(t.Context(), f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p = NewPoller(s)
	// 模拟响应丢失；重开后先验证租约有效，再推进至退避结束。
	req.WaitSeconds = new(0)
	req.ConsumerID = "again"
	if out, err := p.Claim(t.Context(), f.identity, req); err != nil || len(out) != 0 {
		t.Fatalf("重启后抢占有效租约: %v", err)
	}
	p.now = func() time.Time { return before[0].LeaseUntil.Add(10 * time.Second) }
	after, err := p.Claim(t.Context(), f.identity, req)
	if err != nil || len(after) != 1 || after[0].DeliveryID != before[0].DeliveryID || after[0].Attempt != 2 ||
		after[0].LeaseToken == before[0].LeaseToken || !bytes.Equal(after[0].Event, before[0].Event) {
		t.Fatalf("到期重领快照异常: %v", err)
	}
}

func TestPollBounds(t *testing.T) {
	f := setupClaim(t)
	p := NewPoller(f.store)
	for _, req := range []ClaimRequest{
		{}, {ConsumerID: strings.Repeat("界", 129)}, {ConsumerID: "\xff"},
		{ConsumerID: "c", WaitSeconds: new(-1)}, {ConsumerID: "c", WaitSeconds: new(31)},
		{ConsumerID: "c", Limit: new(0)}, {ConsumerID: "c", Limit: new(101)},
	} {
		if out, err := p.Claim(t.Context(), f.identity, req); out != nil || !errors.Is(err, ErrInvalidClaim) {
			t.Fatalf("参数边界: %v", err)
		}
	}
	for range 21 {
		enqueue(t, f.store, f.identity.BotID())
	}
	req := ClaimRequest{ConsumerID: strings.Repeat("界", 128)}
	if out, err := p.Claim(t.Context(), f.identity, req); err != nil || len(out) != 20 {
		t.Fatalf("默认批次: %d %v", len(out), err)
	}
	req.Limit = new(100)
	req.WaitSeconds = new(30)
	if out, err := p.Claim(t.Context(), f.identity, req); err != nil || len(out) != 1 {
		t.Fatalf("最大批次: %d %v", len(out), err)
	}
	checkReleased(t, f.identity)
}
