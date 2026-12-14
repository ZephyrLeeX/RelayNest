// Package delivery 提供应用事件的可信事务领取操作。
package delivery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"time"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/changes"
	"relaynest/server/internal/idempotency"
)

const (
	initialLease = 120 * time.Second
	attemptLimit = 8
	fixedUTC     = "2006-01-02T15:04:05.000000000Z"
)

var (
	ErrInvalidClaim = errors.New("delivery: invalid claim")
	ErrUnavailable  = errors.New("delivery: claim unavailable")
)

type Claimed struct {
	DeliveryID      string
	EventID         string
	Attempt         int64
	RetryGeneration changes.Sequence
	LeaseToken      string
	LeaseUntil      time.Time
	Event           json.RawMessage
}

type pending struct {
	id, eventID, payload, state           string
	version, attempt, generation, enqueue int64
}

// ClaimPendingTx 只领取本 Bot 的到期管理员消息与按钮回调事件。调用方必须传播错误，
// 并在外层写事务实际提交后才发布候选及租约令牌。
func ClaimPendingTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, consumer string, limit int, now time.Time) ([]Claimed, error) {
	now = now.UTC()
	until := now.Add(initialLease)
	if ctx == nil || tx == nil || now.IsZero() || now.Year() < 1 || now.Year() > 9999 || until.Year() > 9999 ||
		consumer == "" || !utf8.ValidString(consumer) || utf8.RuneCountInString(consumer) > 128 || limit < 1 || limit > 100 {
		return nil, ErrInvalidClaim
	}
	botID := identity.BotID()
	if err := bots.AuthorizeTx(ctx, tx, identity, botID, bots.Claim); err != nil {
		return nil, err
	}
	var before int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return nil, err
	}
	expired, err := expireLeasesTx(ctx, tx, identity, now)
	if err != nil {
		return nil, err
	}
	jobs, err := selectPendingTx(ctx, tx, botID, limit, now)
	if err != nil {
		return nil, err
	}
	candidates := make([]Claimed, 0, len(jobs))
	if len(jobs) == 0 && expired == 0 {
		return candidates, nil
	}
	for _, job := range jobs {
		candidate, err := leasePendingTx(ctx, tx, identity, consumer, job, now, until)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	if err := bots.AuthorizeTx(ctx, tx, identity, botID, bots.Claim); err != nil {
		return nil, err
	}
	// 拒绝触发器造成的额外业务写入，避免发布与持久状态不一致的整批候选。
	var after int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return nil, err
	}
	if after-before != int64(len(jobs)+expired)*2 {
		return nil, ErrUnavailable
	}
	return candidates, nil
}

func selectPendingTx(ctx context.Context, tx *sql.Tx, botID string, limit int, now time.Time) ([]pending, error) {
	query, err := dueQuery(ctx, tx, botID, now.Format(fixedUTC))
	if err != nil || query == "" {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, query, botID, now.Format(fixedUTC), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pending
	for rows.Next() {
		var j pending
		var payload, due any
		var e interaction
		if err := rows.Scan(&j.id, &j.eventID, &payload, &j.version, &j.attempt, &j.generation, &j.enqueue, &due, &j.state,
			&e.botID, &e.messageID, &e.revision, &e.buttonID, &e.data, &e.adminID, &e.deviceID, &e.createdAt); err != nil {
			return nil, err
		}
		text, textOK := payload.(string)
		dueText, dueOK := due.(string)
		dueTime, err := time.Parse(time.RFC3339Nano, dueText)
		if !textOK || !dueOK || err != nil || dueTime.IsZero() || dueTime.Year() < 1 ||
			dueText != dueTime.UTC().Format(time.RFC3339Nano) || dueTime.After(now) ||
			!idempotency.ValidKey(j.id) || !idempotency.ValidKey(j.eventID) ||
			j.version < 1 || j.version == math.MaxInt64 || j.attempt < 0 || j.attempt >= attemptLimit || j.generation < 0 || j.enqueue < 1 ||
			(j.state == "retry_wait" && j.attempt == 0) || !validEvent(text, botID, e) {
			return nil, ErrUnavailable
		}
		j.payload = text
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, rows.Close()
}

func leasePendingTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, consumer string, job pending, now, until time.Time) (Claimed, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return Claimed{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	botID := identity.BotID()
	result, err := tx.ExecContext(ctx, `UPDATE deliveries SET state='leased',state_version=state_version+1,
      lease_consumer_id=?,lease_token_hash=?,lease_started_at=?,lease_until=?,lease_credential_generation=?
      WHERE delivery_id=? AND bot_id=? AND state=? AND state_version=?`,
		consumer, digest[:], now.Format(fixedUTC), until.Format(fixedUTC), identity.Generation(), job.id, botID, job.state, job.version)
	if err != nil {
		return Claimed{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return Claimed{}, ErrUnavailable
	}
	if err := appendDeliveryChange(ctx, tx, botID, job.id, job.version+1, now); err != nil {
		return Claimed{}, err
	}
	// attempt 是已消耗次数，只有后续实际租约超时才增加持久值。
	return Claimed{DeliveryID: job.id, EventID: job.eventID, Attempt: job.attempt + 1,
		RetryGeneration: changes.Sequence(job.generation), LeaseToken: token, LeaseUntil: until, Event: json.RawMessage(job.payload)}, nil
}

func appendDeliveryChange(ctx context.Context, tx *sql.Tx, botID, id string, revision int64, now time.Time) error {
	seq, err := changes.Append(ctx, tx, changes.Metadata{Type: changes.DeliveryUpsert, EntityID: id,
		Revision: revision, BotID: &botID, CreatedAt: now})
	if err != nil {
		return err
	}
	// IGNORE 时 LastInsertId 可沿用上次写入的序号，必须确认本次日志确实写入。
	var count int64
	var matches bool
	err = tx.QueryRowContext(ctx, `SELECT changes(),EXISTS(SELECT 1 FROM changes
        WHERE change_seq=? AND type=? AND entity_id=? AND revision=? AND bot_id=? AND created_at=?)`,
		seq, changes.DeliveryUpsert, id, revision, botID, now.Format(time.RFC3339Nano)).Scan(&count, &matches)
	if err != nil {
		return err
	}
	if count != 1 || !matches {
		return ErrUnavailable
	}
	return nil
}
