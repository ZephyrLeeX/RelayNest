package delivery

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/storage"
)

// 每轮至多探测 16 组，每组独立写事务最多回收 100 条。
// SQLite 的行值 > 可能生成 SeekGE 后逐条跳过相同前缀，拆成两次严格范围定位。
const (
	groupLimit     = 16
	nextGeneration = `SELECT bot_id,lease_credential_generation,lease_until
 FROM deliveries INDEXED BY deliveries_expiry
 WHERE state='leased' AND bot_id=? AND lease_credential_generation>?
 ORDER BY lease_credential_generation,lease_until LIMIT 1`
	nextBot = `SELECT bot_id,lease_credential_generation,lease_until
 FROM deliveries INDEXED BY deliveries_expiry
 WHERE state='leased' AND bot_id>?
 ORDER BY bot_id,lease_credential_generation,lease_until LIMIT 1`
)

func (g leaseGroup) next(ctx context.Context, tx *sql.Tx) (leaseGroup, string, error) {
	var key leaseGroup
	var until string
	err := tx.QueryRowContext(ctx, nextGeneration, g.botID, g.generation).Scan(&key.botID, &key.generation, &until)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, nextBot, g.botID).Scan(&key.botID, &key.generation, &until)
	}
	return key, until, err
}

// 只读阶段只取每组最早截止时间。游标不参与正确性判断，重启可从头扫描。
// 先推进游标再分别提交，满批、旧代次或故障组均不能独占下一轮。
func (cursor *leaseGroup) scan(ctx context.Context, store *storage.Store, now time.Time) error {
	now = now.UTC()
	if now.IsZero() || now.Year() < 1 || now.Year() > 9999 {
		return ErrUnavailable
	}
	stamp := now.Format(fixedUTC)
	var due []leaseGroup
	after := *cursor
	err := store.Read(ctx, func(tx *sql.Tx) error {
		for i := range groupLimit {
			key, until, err := after.next(ctx, tx)
			// 上轮恰好在末组用完配额时直接回到起点，避免空等一个周期。
			if i == 0 && after.botID != "" && errors.Is(err, sql.ErrNoRows) {
				key, until, err = (leaseGroup{}).next(ctx, tx)
			}
			if errors.Is(err, sql.ErrNoRows) {
				after = leaseGroup{}
				break
			}
			if err != nil {
				return err
			}
			after = key
			if until <= stamp {
				due = append(due, key)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	*cursor = after
	var first error
	for _, key := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := store.Write(ctx, func(tx *sql.Tx) error {
			return key.recoverTx(ctx, tx, now)
		})
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (g leaseGroup) recoverTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	// 后台任务没有消费者身份。与停用、轮换、续约及 ACK 在写事务内串行裁决。
	var eligible bool
	var before, after int64
	err := tx.QueryRowContext(ctx, `SELECT total_changes(), EXISTS(
 SELECT 1 FROM bots b JOIN bot_credentials c ON c.bot_id=b.id
 WHERE b.id=? AND b.enabled=1 AND b.can_receive=1 AND c.kind=? AND c.generation=?)`,
		g.botID, bots.APIToken, g.generation).Scan(&before, &eligible)
	if err != nil || !eligible {
		return err
	}
	n, err := expireGroupTx(ctx, tx, g, now)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	if after-before != 2*int64(n) {
		return ErrUnavailable
	}
	return nil
}
