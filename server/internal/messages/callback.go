package messages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

// CreateCallbackTx 仅限 SessionStore.WithAuthorizedWrite 内部使用，sessionID 必须取自
// 同一受信 actor.Session.ID。外层负责凭据与实例复核、传播错误并在提交后发布回执。
func (r *Repository) CreateCallbackTx(ctx context.Context, tx *sql.Tx, sessionID, botID, key string, in CallbackRequest) (CallbackReceipt, error) {
	if ctx == nil || tx == nil || r == nil || r.now == nil || r.random == nil || !idempotency.ValidKey(botID) {
		return CallbackReceipt{}, ErrInvalid
	}
	botID = strings.ToLower(botID)
	device, err := r.authorizeCallbackTx(ctx, tx, sessionID, botID)
	if err != nil {
		return CallbackReceipt{}, err
	}
	if !idempotency.ValidKey(key) || !idempotency.ValidKey(in.MessageID) || in.MessageRevision < 1 || in.ButtonID == "" || !utf8.ValidString(in.ButtonID) {
		return CallbackReceipt{}, ErrInvalid
	}
	in.MessageID = strings.ToLower(in.MessageID)
	// 单管理员跨会话、跨设备共用键。首次设备仅随投递快照持久化。
	data, err := json.Marshal(struct {
		BotID string `json:"bot_id"`
		CallbackRequest
	}{botID, in})
	if err != nil {
		return CallbackReceipt{}, err
	}
	digest := sha256.Sum256(data)
	scope := idempotency.Scope{Identity: "administrator", Operation: "createCallback", Key: key}
	record, found, err := idempotency.LookupTx(ctx, tx, scope, digest)
	if err != nil {
		return CallbackReceipt{}, err
	}
	if found {
		// 仅读当前授权域，不能因后续编辑、按钮移除或附件变更误拒重试。
		var allowed int
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM messages WHERE bot_id=? AND id=?", botID, in.MessageID).Scan(&allowed)
		if errors.Is(err, sql.ErrNoRows) {
			return CallbackReceipt{}, ErrHistoryNotFound
		}
		if err != nil {
			return CallbackReceipt{}, err
		}
		return readCallbackReceipt(record, in)
	}
	m, err := r.GetHistoryMessageTx(ctx, tx, botID, in.MessageID)
	if err != nil {
		return CallbackReceipt{}, err
	}
	value, err := callbackValue(m, in)
	if err != nil {
		return CallbackReceipt{}, err
	}
	receipt, err := r.enqueueCallbackTx(ctx, tx, m, device, in, value)
	if err != nil {
		return CallbackReceipt{}, err
	}
	data, err = json.Marshal(receipt)
	if err != nil {
		return CallbackReceipt{}, err
	}
	record = idempotency.Record{Digest: digest, MessageID: m.ID, DeliveryID: &receipt.DeliveryID, Result: data}
	if err = idempotency.InsertTx(ctx, tx, scope, record); err != nil {
		return CallbackReceipt{}, err
	}
	saved, found, err := idempotency.LookupTx(ctx, tx, scope, digest)
	if err != nil {
		return CallbackReceipt{}, err
	}
	if !found || saved.MessageID != m.ID || saved.DeliveryID == nil || *saved.DeliveryID != receipt.DeliveryID || !bytes.Equal(saved.Result, data) {
		return CallbackReceipt{}, ErrAffectedRows
	}
	current, err := r.authorizeCallbackTx(ctx, tx, sessionID, botID)
	if err != nil {
		return CallbackReceipt{}, err
	}
	if current != device {
		return CallbackReceipt{}, ErrCallbackSession
	}
	return receipt, nil
}

func readCallbackReceipt(record idempotency.Record, in CallbackRequest) (CallbackReceipt, error) {
	// 缺失或 null 不能被 JSON 零值伪装为合法空串。
	var stored struct {
		CallbackReceipt
		Data *string `json:"callback_data"`
	}
	if err := json.Unmarshal(record.Result, &stored); err != nil {
		return CallbackReceipt{}, err
	}
	if stored.Data == nil {
		return CallbackReceipt{}, ErrAffectedRows
	}
	out := stored.CallbackReceipt
	out.CallbackData = *stored.Data
	if record.MessageID != in.MessageID || record.DeliveryID == nil || *record.DeliveryID != out.DeliveryID || in != out.CallbackRequest ||
		!idempotency.ValidKey(out.EventID) || !idempotency.ValidKey(out.DeliveryID) ||
		out.CreatedAt.IsZero() || len(out.CallbackData) > 4096 {
		return CallbackReceipt{}, ErrAffectedRows
	}
	return out, nil
}

func callbackValue(m Message, in CallbackRequest) (string, error) {
	if m.Revision != in.MessageRevision {
		return "", ErrButtonStale
	}
	var buttons [][]Button
	if !utf8.Valid(m.ButtonsJSON) || json.Unmarshal(m.ButtonsJSON, &buttons) != nil {
		return "", ErrInvalid
	}
	var value *string
	for _, row := range buttons {
		for _, b := range row {
			if b.ID != in.ButtonID {
				continue
			}
			if b.URL != nil || b.CallbackData == nil {
				return "", ErrButtonStale
			}
			if value != nil || len(*b.CallbackData) > 4096 {
				return "", ErrInvalid
			}
			value = b.CallbackData
		}
	}
	if value == nil {
		return "", ErrButtonStale
	}
	return *value, nil
}

func (r *Repository) authorizeCallbackTx(ctx context.Context, tx *sql.Tx, sessionID, botID string) (string, error) {
	var device string
	now := r.now().UnixNano()
	err := tx.QueryRowContext(ctx, `SELECT s.device_id FROM sessions s JOIN administrator a
 ON a.id=1 AND a.auth_generation=s.auth_generation WHERE s.id=? AND s.client_type='android'
 AND s.revoked=0 AND s.idle_expires_at>? AND s.absolute_expires_at>?`, sessionID, now, now).Scan(&device)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !idempotency.ValidKey(device) {
		return "", ErrCallbackSession
	}
	if err != nil {
		return "", err
	}
	var enabled, receive bool
	err = tx.QueryRowContext(ctx, "SELECT enabled,can_receive FROM bots WHERE id=?", botID).Scan(&enabled, &receive)
	if errors.Is(err, sql.ErrNoRows) {
		return "", bots.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if !enabled {
		return "", ErrBotDisabled
	}
	if !receive {
		return "", bots.ErrForbidden
	}
	return device, nil
}
