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
	id, eventID, payload                  string
	version, attempt, generation, enqueue int64
}

// ClaimPendingTx 只领取本 Bot 的到期管理员消息事件。调用方必须传播错误，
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
	jobs, err := selectPendingTx(ctx, tx, botID, limit, now)
	if err != nil {
		return nil, err
	}
	candidates := make([]Claimed, 0, len(jobs))
	if len(jobs) == 0 {
		return candidates, nil
	}
	var before int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return nil, err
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
	if after-before != int64(len(jobs))*2 {
		return nil, ErrUnavailable
	}
	return candidates, nil
}

func selectPendingTx(ctx context.Context, tx *sql.Tx, botID string, limit int, now time.Time) ([]pending, error) {
	// 旧 RFC3339Nano 写入省略尾零和整秒小数。比较前补齐九位，保留同秒精度及旧数据原值。
	rows, err := tx.QueryContext(ctx, `SELECT delivery_id,event_id,payload_json,state_version,attempt,retry_generation,enqueue_seq,next_attempt_at
        FROM deliveries WHERE bot_id=? AND state='pending'
        AND substr(next_attempt_at,1,19)||'.'||substr(
            CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
            || '000000000',1,9)||'Z' <= ?
        ORDER BY enqueue_seq,delivery_id LIMIT ?`, botID, now.Format(fixedUTC), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pending
	for rows.Next() {
		var j pending
		var payload, due any
		if err := rows.Scan(&j.id, &j.eventID, &payload, &j.version, &j.attempt, &j.generation, &j.enqueue, &due); err != nil {
			return nil, err
		}
		text, textOK := payload.(string)
		dueText, dueOK := due.(string)
		dueTime, err := time.Parse(time.RFC3339Nano, dueText)
		if !textOK || !dueOK || err != nil || dueTime.IsZero() || dueTime.Year() < 1 ||
			dueText != dueTime.UTC().Format(time.RFC3339Nano) || dueTime.After(now) ||
			!idempotency.ValidKey(j.id) || !idempotency.ValidKey(j.eventID) ||
			j.version < 1 || j.version == math.MaxInt64 || j.attempt < 0 || j.attempt >= attemptLimit || j.generation < 0 || j.enqueue < 1 ||
			!validEvent(text, botID) {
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

func validEvent(payload, botID string) bool {
	var event struct {
		Type    string
		Message struct {
			ID     string
			BotID  string `json:"bot_id"`
			Sender string
		}
	}
	return utf8.ValidString(payload) && json.Unmarshal([]byte(payload), &event) == nil &&
		event.Type == "message.created" && idempotency.ValidKey(event.Message.ID) &&
		event.Message.BotID == botID && event.Message.Sender == "administrator"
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
      WHERE delivery_id=? AND bot_id=? AND state='pending' AND state_version=?`,
		consumer, digest[:], now.Format(fixedUTC), until.Format(fixedUTC), identity.Generation(), job.id, botID, job.version)
	if err != nil {
		return Claimed{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return Claimed{}, ErrUnavailable
	}
	seq, err := changes.Append(ctx, tx, changes.Metadata{Type: changes.DeliveryUpsert, EntityID: job.id,
		Revision: job.version + 1, BotID: &botID, CreatedAt: now})
	if err != nil {
		return Claimed{}, err
	}
	// IGNORE 时 LastInsertId 可沿用上次写入的序号，必须确认本次日志确实写入。
	var count int64
	var matches bool
	err = tx.QueryRowContext(ctx, `SELECT changes(),EXISTS(SELECT 1 FROM changes
        WHERE change_seq=? AND type=? AND entity_id=? AND revision=? AND bot_id=? AND created_at=?)`,
		seq, changes.DeliveryUpsert, job.id, job.version+1, botID, now.Format(time.RFC3339Nano)).Scan(&count, &matches)
	if err != nil {
		return Claimed{}, err
	}
	if count != 1 || !matches {
		return Claimed{}, ErrUnavailable
	}
	// attempt 是已消耗次数，只有后续实际租约超时才增加持久值。
	return Claimed{DeliveryID: job.id, EventID: job.eventID, Attempt: job.attempt + 1,
		RetryGeneration: changes.Sequence(job.generation), LeaseToken: token, LeaseUntil: until, Event: json.RawMessage(job.payload)}, nil
}
