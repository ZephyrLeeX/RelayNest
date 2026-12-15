package delivery

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

var (
	ErrInvalidLease       = errors.New("delivery: invalid lease request")
	ErrLeaseConflict      = errors.New("delivery: lease conflict")
	ErrLeaseLimitExceeded = errors.New("delivery: lease limit exceeded")
)

type LeaseRequest struct {
	DeliveryID string
	ConsumerID string
	LeaseToken string
}

type AckReceipt struct {
	DeliveryID string
	EventID    string
	AckedAt    time.Time
}

type lease struct {
	id, event           string
	version, before     int64
	start, until, acked time.Time
}

// 两种操作共用同一授权和租约检查。已完成租约使用独立摘要，绝不恢复活跃租约。
const leaseQuery = `SELECT event_id,state,state_version,attempt,
 coalesce(lease_consumer_id,ack_consumer_id,''),coalesce(lease_token_hash,ack_token_hash),
 coalesce(lease_credential_generation,ack_credential_generation,0),
 coalesce(lease_started_at,''),coalesce(lease_until,''),coalesce(acked_at,''),total_changes()
 FROM deliveries WHERE delivery_id=? AND bot_id=?`

func lookupLease(ctx context.Context, tx *sql.Tx, identity bots.Identity, req LeaseRequest, now time.Time, op bots.Operation) (lease, error) {
	if ctx == nil || tx == nil {
		return lease{}, ErrInvalidLease
	}
	if err := bots.AuthorizeTx(ctx, tx, identity, identity.BotID(), op); err != nil {
		return lease{}, err
	}
	if !idempotency.ValidKey(req.DeliveryID) || req.ConsumerID == "" || !utf8.ValidString(req.ConsumerID) || utf8.RuneCountInString(req.ConsumerID) > 128 ||
		req.LeaseToken == "" || !utf8.ValidString(req.LeaseToken) || now.IsZero() || now.Year() < 1 || now.Year() > 9999 {
		return lease{}, ErrInvalidLease
	}
	l := lease{id: strings.ToLower(req.DeliveryID)}
	var state, consumer, start, end, acked string
	var attempt, generation int64
	var hash []byte
	err := tx.QueryRowContext(ctx, leaseQuery, l.id, identity.BotID()).Scan(&l.event, &state, &l.version, &attempt, &consumer, &hash, &generation, &start, &end, &acked, &l.before)
	if errors.Is(err, sql.ErrNoRows) {
		return lease{}, bots.ErrNotFound
	}
	if err != nil {
		return lease{}, err
	}
	if state != "leased" && (op != bots.ACK || state != "acked") {
		return lease{}, ErrLeaseConflict
	}
	digest := sha256.Sum256([]byte(req.LeaseToken))
	if subtle.ConstantTimeCompare(hash, digest[:]) != 1 || consumer != req.ConsumerID || generation != identity.Generation() {
		return lease{}, ErrLeaseConflict
	}
	if !idempotency.ValidKey(l.event) || attempt < 0 || attempt >= attemptLimit || l.version < 1 {
		return lease{}, ErrUnavailable
	}
	if state == "acked" {
		l.acked, err = time.Parse(fixedUTC, acked)
		if err != nil || l.acked.IsZero() || l.acked.Year() < 1 || l.acked.Format(fixedUTC) != acked {
			return lease{}, ErrUnavailable
		}
		return l, nil
	}
	l.start, err = time.Parse(fixedUTC, start)
	if err != nil || l.start.IsZero() || l.start.Year() < 1 || l.start.Format(fixedUTC) != start {
		return lease{}, ErrUnavailable
	}
	l.until, err = time.Parse(fixedUTC, end)
	if err != nil || l.until.Format(fixedUTC) != end || !l.until.After(l.start) || l.until.Sub(l.start) > 10*time.Minute || l.version == math.MaxInt64 {
		return lease{}, ErrUnavailable
	}
	if now.Before(l.start) || !now.Before(l.until) {
		return lease{}, ErrLeaseConflict
	}
	return l, nil
}

// AckTx 仅确认可靠接收。调用方必须传播事务错误，提交成功后才能返回回执。
func AckTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, req LeaseRequest, now time.Time) (AckReceipt, error) {
	now = now.UTC()
	l, err := lookupLease(ctx, tx, identity, req, now, bots.ACK)
	if err != nil {
		return AckReceipt{}, err
	}
	if !l.acked.IsZero() {
		return AckReceipt{l.id, l.event, l.acked}, nil
	}

	// 回调的父消息外键在 interaction_events，删除该行级联释放点击时的附件。
	// 先记录保护行数，以便发现触发器忽略删除或额外写入，当前消息引用不参与释放。
	var refs int64
	err = tx.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM delivery_attachments WHERE event_id=?1)+
 (SELECT count(*) FROM interaction_events WHERE event_id=?1)+
 (SELECT count(*) FROM interaction_attachments WHERE event_id=?1)`, l.event).Scan(&refs)
	if err != nil {
		return AckReceipt{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE deliveries SET state='acked',state_version=state_version+1,
 acked_at=?,ack_consumer_id=lease_consumer_id,ack_token_hash=lease_token_hash,ack_credential_generation=lease_credential_generation,
 lease_consumer_id=NULL,lease_token_hash=NULL,lease_started_at=NULL,lease_until=NULL,lease_credential_generation=NULL
 WHERE delivery_id=? AND bot_id=? AND state='leased' AND state_version=? AND lease_credential_generation=? AND lease_until=?`,
		now.Format(fixedUTC), l.id, identity.BotID(), l.version, identity.Generation(), l.until.Format(fixedUTC))
	if err != nil {
		return AckReceipt{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return AckReceipt{}, ErrUnavailable
	}
	for _, q := range []string{"DELETE FROM delivery_attachments WHERE event_id=?", "DELETE FROM interaction_events WHERE event_id=?"} {
		if _, err := tx.ExecContext(ctx, q, l.event); err != nil {
			return AckReceipt{}, err
		}
	}
	if err := l.finish(ctx, tx, identity, bots.ACK, now, refs); err != nil {
		return AckReceipt{}, err
	}
	return AckReceipt{l.id, l.event, now}, nil
}

func (l lease) finish(ctx context.Context, tx *sql.Tx, identity bots.Identity, op bots.Operation, now time.Time, refs int64) error {
	if err := appendDeliveryChange(ctx, tx, identity.BotID(), l.id, l.version+1, now); err != nil {
		return err
	}
	if err := bots.AuthorizeTx(ctx, tx, identity, identity.BotID(), op); err != nil {
		return err
	}
	var after int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	if after-l.before != 2+refs {
		return ErrUnavailable
	}
	return nil
}
