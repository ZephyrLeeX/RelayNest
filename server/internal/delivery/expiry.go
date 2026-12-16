package delivery

import (
	"context"
	"database/sql"
	"math"
	"math/rand/v2"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

const expiredQuery = `SELECT delivery_id,state_version,attempt,lease_started_at,lease_until
 FROM deliveries INDEXED BY deliveries_expiry
 WHERE bot_id=? AND lease_credential_generation=? AND state='leased' AND lease_until<=?
 ORDER BY lease_until,delivery_id LIMIT 100`

type expiredLease struct {
	id, start, end   string
	version, attempt int64
}

// 每个领取事务至多回收一批本 Bot 当前代次的过期租约。先关闭游标再更新同一索引。
func expireLeasesTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, now time.Time) (int, error) {
	return expireGroupTx(ctx, tx, leaseGroup{identity.BotID(), identity.Generation()}, now)
}

// 分组键只限定租约范围，调用者须在同一写事务校验领取权限或扫描资格。
type leaseGroup struct {
	botID      string
	generation int64
}

func expireGroupTx(ctx context.Context, tx *sql.Tx, group leaseGroup, now time.Time) (int, error) {
	rows, err := tx.QueryContext(ctx, expiredQuery, group.botID, group.generation, now.Format(fixedUTC))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var batch []expiredLease
	for rows.Next() {
		var l expiredLease
		if err := rows.Scan(&l.id, &l.version, &l.attempt, &l.start, &l.end); err != nil {
			return 0, err
		}
		batch = append(batch, l)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for _, l := range batch {
		if err := l.expire(ctx, tx, group, now); err != nil {
			return 0, err
		}
	}
	return len(batch), nil
}

func (l expiredLease) expire(ctx context.Context, tx *sql.Tx, group leaseGroup, now time.Time) error {
	start, err := time.Parse(fixedUTC, l.start)
	if err != nil || start.IsZero() || start.Year() < 1 || start.Format(fixedUTC) != l.start {
		return ErrUnavailable
	}
	end, err := time.Parse(fixedUTC, l.end)
	if err != nil || end.Format(fixedUTC) != l.end || end.After(now) || !end.After(start) || end.Sub(start) > 10*time.Minute ||
		!idempotency.ValidKey(l.id) || l.version < 1 || l.version == math.MaxInt64 || l.attempt < 0 || l.attempt >= attemptLimit {
		return ErrUnavailable
	}

	// 从实际过期时刻计算，断链或停机跨过退避期后可立即重领。每次转换单独写变更。
	state, due := "failed", ""
	if l.attempt+1 < attemptLimit {
		next := end.Add(retryDelay(l.attempt + 1))
		if next.Year() > 9999 {
			return ErrUnavailable
		}
		state, due = "retry_wait", next.Format(time.RFC3339Nano)
	}
	botID := group.botID
	result, err := tx.ExecContext(ctx, `UPDATE deliveries SET state=?,state_version=state_version+1,
 attempt=attempt+1,next_attempt_at=?,lease_consumer_id=NULL,lease_token_hash=NULL,
 lease_started_at=NULL,lease_until=NULL,lease_credential_generation=NULL
 WHERE delivery_id=? AND bot_id=? AND state='leased' AND state_version=? AND attempt=?
 AND lease_credential_generation=? AND lease_until=?`, state, due, l.id, botID, l.version, l.attempt, group.generation, l.end)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrUnavailable
	}
	return appendDeliveryChange(ctx, tx, botID, l.id, l.version+1, now)
}

func retryDelay(attempt int64) time.Duration {
	const capDelay = 30 * time.Minute
	base := 5 * time.Second
	for i := int64(1); i < attempt && base < capDelay; i++ {
		base *= 2
	}
	base = min(base, capDelay)
	spread := base / 5
	return min(capDelay, base-spread+rand.N(2*spread+1))
}
