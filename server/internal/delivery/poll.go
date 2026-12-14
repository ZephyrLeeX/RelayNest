package delivery

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/storage"
)

var ErrTooManyWaiters = errors.New("delivery: too many waiters")

// ClaimRequest 用 nil 区分省略字段与显式零值。
type ClaimRequest struct {
	ConsumerID  string
	WaitSeconds *int
	Limit       *int
}

type Poller struct {
	store *storage.Store
	now   func() time.Time
}

func NewPoller(store *storage.Store) *Poller {
	return &Poller{store: store, now: time.Now}
}

// 同一进程的不同 Store 也可能访问同一队列。按 Bot 共享配额，不按消费者或凭据代次拆分。
var waiters = struct {
	sync.Mutex
	byBot map[string]map[chan struct{}]struct{}
}{byBot: make(map[string]map[chan struct{}]struct{})}

func subscribe(botID string) (chan struct{}, error) {
	waiters.Lock()
	defer waiters.Unlock()
	group := waiters.byBot[botID]
	if len(group) >= 2 {
		return nil, ErrTooManyWaiters
	}
	if group == nil {
		group = make(map[chan struct{}]struct{})
		waiters.byBot[botID] = group
	}
	ch := make(chan struct{}, 1)
	group[ch] = struct{}{}
	return ch, nil
}

func unsubscribe(botID string, ch chan struct{}) {
	waiters.Lock()
	defer waiters.Unlock()
	group := waiters.byBot[botID]
	delete(group, ch)
	if len(group) == 0 {
		delete(waiters.byBot, botID)
	}
}

// Wake 供入队或授权变化提交后调用。每个请求只保留一条提示，丢失时由周期复查兜底。
func (p *Poller) Wake(botID string) {
	waiters.Lock()
	defer waiters.Unlock()
	for ch := range waiters.byBot[botID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Claim 在首次查询前订阅，避免查询与等待之间遗漏提示。零等待只做一次领取，不占名额。
func (p *Poller) Claim(ctx context.Context, identity bots.Identity, req ClaimRequest) ([]Claimed, error) {
	seconds, limit := 25, 20
	if req.WaitSeconds != nil {
		seconds = *req.WaitSeconds
	}
	if req.Limit != nil {
		limit = *req.Limit
	}
	if ctx == nil || seconds < 0 || seconds > 30 || limit < 1 || limit > 100 ||
		req.ConsumerID == "" || !utf8.ValidString(req.ConsumerID) || utf8.RuneCountInString(req.ConsumerID) > 128 {
		return nil, ErrInvalidClaim
	}
	if p == nil || p.store == nil {
		return nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	botID := identity.BotID()
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	var wake chan struct{}
	if seconds > 0 {
		var err error
		wake, err = subscribe(botID)
		if err != nil {
			return nil, err
		}
		defer unsubscribe(botID, wake)
	}
	for {
		// 合并节流期间已提交的提示。之后到达的提示保留给下一轮。
		select {
		case <-wake:
		default:
		}
		// 用查询开始时间判断末查，避免查询期间超时时直接返回过期的空结果。
		final := !time.Now().Before(deadline)
		var out []Claimed
		err := p.store.Write(ctx, func(tx *sql.Tx) error {
			var err error
			out, err = ClaimPendingTx(ctx, tx, identity, req.ConsumerID, limit, p.now())
			return err
		})
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(out) > 0 || final {
			return out, nil
		}
		// 事务已结束。按本次完成时间重新计时，慢查询不会积累待执行的扫描。
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(time.Second*2, time.Until(deadline))):
		case <-wake:
			// 合并连续提示，限制高频空查。超时末查不受节流延迟。
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(min(100*time.Millisecond, time.Until(deadline))):
			}
		}
	}
}
