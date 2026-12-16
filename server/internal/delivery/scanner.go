package delivery

import (
	"context"
	"sync/atomic"
	"time"

	"relaynest/server/internal/storage"
)

type Scanner struct {
	store   *storage.Store
	now     func() time.Time
	after   func(time.Duration) <-chan time.Time
	running atomic.Bool
}

func NewScanner(store *storage.Store) *Scanner {
	return &Scanner{store: store, now: time.Now, after: time.After}
}

// Run 立即恢复一轮，此后每轮结束后再等待五秒。同步报告通用错误，
// 不泄露数据库细节；单轮失败仍参与轮转，取消时返回上下文错误。
func (s *Scanner) Run(ctx context.Context, onError func(error)) error {
	if ctx == nil || s == nil || s.store == nil || !s.running.CompareAndSwap(false, true) {
		return ErrUnavailable
	}
	defer s.running.Store(false)
	var cursor leaseGroup
	for ctx.Err() == nil {
		if err := cursor.scan(ctx, s.store, s.now()); err != nil && ctx.Err() == nil && onError != nil {
			onError(ErrUnavailable)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.after(5 * time.Second):
		}
	}
	return ctx.Err()
}
