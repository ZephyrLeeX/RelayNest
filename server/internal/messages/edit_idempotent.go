package messages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

const editBotMessageOperation = "editBotMessage"

// EditIdempotentApplication 仅在真实 SQLite 提交后发布完整编辑结果。
func (r *Repository) EditIdempotentApplication(ctx context.Context, identity bots.Identity, key string, in EditApplicationInput) (Edited, error) {
	if ctx == nil || r == nil || r.store == nil {
		return Edited{}, ErrInvalid
	}
	var candidate Edited
	err := r.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		candidate, err = r.EditIdempotentApplicationTx(ctx, tx, identity, key, in)
		return err
	})
	if err != nil {
		return Edited{}, err
	}
	return candidate, nil
}

// EditIdempotentApplicationTx 复核当前凭据后重放原回执，新编辑才执行 CAS。
// 调用方必须传播所有错误并在自己的事务成功提交后发布候选。
func (r *Repository) EditIdempotentApplicationTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, key string, in EditApplicationInput) (Edited, error) {
	replacement := editReplacement{reply: in.ReplyToMessageID}
	edit := in.EditTextButtonsInput
	buttons, err := r.prepareApplicationEditTx(ctx, tx, identity, edit, &replacement)
	if err != nil {
		return Edited{}, err
	}
	if !idempotency.ValidKey(key) {
		return Edited{}, ErrInvalid
	}
	replacement.attachments, err = normalizeEditAttachments(in.Attachments)
	if err != nil {
		return Edited{}, err
	}
	edit.MessageID = strings.ToLower(edit.MessageID)
	if replacement.reply != nil {
		reply := strings.ToLower(*replacement.reply)
		replacement.reply = &reply
	}
	if edit.Text == "" && len(edit.Buttons) == 0 && len(replacement.attachments) == 0 {
		return Edited{}, ErrInvalid
	}
	digest, err := editDigest(edit, replacement, buttons)
	if err != nil {
		return Edited{}, err
	}
	scope := idempotency.Scope{Identity: "bot:" + identity.BotID(), Operation: editBotMessageOperation, Key: key}
	record, found, err := idempotency.LookupTx(ctx, tx, scope, digest)
	if err != nil {
		return Edited{}, err
	}
	if found {
		// 只复核消息的当前授权域，不用后来版本的内容或资源状态替代原回执。
		var allowed int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM messages WHERE id=? AND bot_id=? AND sender='application'",
			edit.MessageID, edit.BotID).Scan(&allowed)
		if errors.Is(err, sql.ErrNoRows) {
			return Edited{}, ErrHistoryNotFound
		}
		if err != nil {
			return Edited{}, err
		}
		return readEditReceipt(record, edit, replacement, buttons)
	}
	return r.applyApplicationEditTx(ctx, tx, identity, edit, &replacement, buttons, func(candidate Edited) error {
		return saveEditReceiptTx(ctx, tx, scope, digest, candidate)
	})
}

func editDigest(edit EditTextButtonsInput, replacement editReplacement, buttons json.RawMessage) ([32]byte, error) {
	// 空数组和省略等价，由调用方统一 UUID 大小写，文本和数组顺序保留。
	data, err := json.Marshal(struct {
		BotID            string                `json:"bot_id"`
		MessageID        string                `json:"message_id"`
		ExpectedRevision int64                 `json:"expected_revision"`
		Format           string                `json:"format"`
		Text             string                `json:"text"`
		Buttons          json.RawMessage       `json:"buttons"`
		Reply            *string               `json:"reply_to_message_id"`
		Attachments      []AttachmentReference `json:"attachments"`
	}{edit.BotID, edit.MessageID, edit.ExpectedRevision, edit.Format, edit.Text, buttons, replacement.reply, replacement.attachments})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(data), nil
}

// 编辑结果专用持久表示。旧创建回执及不可变投递 JSON 保持其原有形状。
type editReceipt struct {
	Result      Edited                `json:"result"`
	Reply       *string               `json:"reply_to_message_id"`
	Attachments []AttachmentReference `json:"attachments"`
}

func saveEditReceiptTx(ctx context.Context, tx *sql.Tx, scope idempotency.Scope, digest [32]byte, result Edited) error {
	data, err := json.Marshal(editReceipt{result, result.Message.CurrentReplyToMessageID(), result.Message.AttachmentRefs})
	if err != nil {
		return err
	}
	record := idempotency.Record{Digest: digest, MessageID: result.Message.ID, Result: data}
	if err := idempotency.InsertTx(ctx, tx, scope, record); err != nil {
		return err
	}
	saved, found, err := idempotency.LookupTx(ctx, tx, scope, digest)
	if err != nil {
		return err
	}
	if !found || saved.MessageID != record.MessageID || saved.DeliveryID != nil || !bytes.Equal(saved.Result, data) {
		return ErrAffectedRows
	}
	return nil
}

func readEditReceipt(record idempotency.Record, edit EditTextButtonsInput, replacement editReplacement, buttons json.RawMessage) (Edited, error) {
	var receipt editReceipt
	if err := json.Unmarshal(record.Result, &receipt); err != nil {
		return Edited{}, err
	}
	m := &receipt.Result.Message
	if record.MessageID != edit.MessageID || record.DeliveryID != nil || m.ID != edit.MessageID || m.BotID != edit.BotID ||
		m.Sender != Application || m.BotSeq < 1 || edit.ExpectedRevision == math.MaxInt64 || m.Revision != edit.ExpectedRevision+1 ||
		m.CreatedChangeSeq == nil || *m.CreatedChangeSeq < 1 || receipt.Result.LastChangeSeq <= *m.CreatedChangeSeq ||
		m.CreatedAt.IsZero() || m.UpdatedAt.IsZero() || m.Format != edit.Format || m.Text != edit.Text || !bytes.Equal(m.ButtonsJSON, buttons) ||
		receipt.Attachments == nil || !slices.Equal(receipt.Attachments, replacement.attachments) ||
		!reflect.DeepEqual(receipt.Reply, replacement.reply) || !reflect.DeepEqual(m.ReplyToMessageID, receipt.Reply) {
		return Edited{}, ErrAffectedRows
	}
	if original := m.OriginalReplyToMessageID; original != nil && (!idempotency.ValidKey(*original) || *original != strings.ToLower(*original)) {
		return Edited{}, ErrAffectedRows
	}
	override := currentReply{present: true}
	if receipt.Reply != nil {
		override.display = sql.NullString{String: *receipt.Reply, Valid: true}
		override.live = override.display
	}
	m.AttachmentRefs = receipt.Attachments
	m.applyCurrentReply(override)
	return receipt.Result, nil
}
