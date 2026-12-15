package delivery

import (
	"context"
	"database/sql"
	"time"

	"relaynest/server/internal/bots"
)

// RenewTx 从当前期限累计续约，保留本次领取的令牌、起点和次数。
// 调用方必须传播事务错误，提交成功后才能公布新期限。
func RenewTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, req LeaseRequest, extendSeconds int, now time.Time) (time.Time, error) {
	now = now.UTC()
	l, err := lookupLease(ctx, tx, identity, req, now, bots.Renew)
	if err != nil {
		return time.Time{}, err
	}
	if extendSeconds < 1 || extendSeconds > 120 {
		return time.Time{}, ErrInvalidLease
	}
	until := l.until.Add(time.Duration(extendSeconds) * time.Second)
	if until.After(l.start.Add(10 * time.Minute)) {
		return time.Time{}, ErrLeaseLimitExceeded
	}
	if until.Year() > 9999 {
		return time.Time{}, ErrUnavailable
	}
	result, err := tx.ExecContext(ctx, `UPDATE deliveries SET state_version=state_version+1,lease_until=?
 WHERE delivery_id=? AND bot_id=? AND state='leased' AND state_version=? AND lease_credential_generation=? AND lease_until=?`,
		until.Format(fixedUTC), l.id, identity.BotID(), l.version, identity.Generation(), l.until.Format(fixedUTC))
	if err != nil {
		return time.Time{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return time.Time{}, ErrUnavailable
	}
	if err := l.finish(ctx, tx, identity, bots.Renew, now, 0); err != nil {
		return time.Time{}, err
	}
	return until, nil
}
