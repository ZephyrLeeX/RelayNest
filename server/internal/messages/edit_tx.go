package messages

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/changes"
	"relaynest/server/internal/idempotency"
)

// EditApplicationTx消费调用方已持有的短写事务，不开/提交事务，不触发创建回调、
// delivery或push。返回成功仍未提交；事务拥有者必须传播错误并在COMMIT后发布。
func (r *Repository) EditApplicationTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, in EditTextButtonsInput) (Edited, error) {
	return r.editApplicationTx(ctx, tx, identity, in, nil)
}

// EditApplicationCurrentReplyTx 使用同一可信事务，保留创建引用与附件关系。
func (r *Repository) EditApplicationCurrentReplyTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, in EditCurrentReplyInput) (Edited, error) {
	return r.editApplicationTx(ctx, tx, identity, in.EditTextButtonsInput, &editReplacement{reply: in.ReplyToMessageID})
}

type editReplacement struct {
	reply *string
	// nil 保留原附件关系。完整替换先归一为空切片或有序引用。
	attachments []AttachmentReference
}

func (r *Repository) editApplicationTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, in EditTextButtonsInput, replacement *editReplacement) (Edited, error) {
	buttons, err := r.prepareApplicationEditTx(ctx, tx, identity, in, replacement)
	if err != nil {
		return Edited{}, err
	}
	return r.applyApplicationEditTx(ctx, tx, identity, in, replacement, buttons, nil)
}

func (r *Repository) prepareApplicationEditTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, in EditTextButtonsInput, replacement *editReplacement) (json.RawMessage, error) {
	if ctx == nil || r == nil || tx == nil || r.now == nil {
		return nil, ErrInvalid
	}
	// 身份复核早于正文和幂等回执读取，公开参数不能代替真实凭据代次。
	if err := bots.AuthorizeTx(ctx, tx, identity, in.BotID, bots.Edit); err != nil {
		return nil, err
	}
	buttons, err := validateEditTextButtons(in)
	if err != nil {
		return nil, err
	}
	if replacement != nil && replacement.reply != nil && !idempotency.ValidKey(*replacement.reply) {
		return nil, ErrInvalid
	}
	// TECH §2.3要求callback仅属于具备接收能力的Bot，不生成投递。
	if editHasCallback(in.Buttons) {
		if err := bots.AuthorizeTx(ctx, tx, identity, in.BotID, bots.Claim); err != nil {
			return nil, err
		}
	}
	return buttons, nil
}

func (r *Repository) applyApplicationEditTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, in EditTextButtonsInput, replacement *editReplacement, buttons json.RawMessage, saveReceipt func(Edited) error) (Edited, error) {
	id := strings.ToLower(in.MessageID)
	m, err := r.GetHistoryMessageTx(ctx, tx, in.BotID, id)
	if err != nil {
		return Edited{}, err
	}
	replaceAttachments := replacement != nil && replacement.attachments != nil
	if m.Sender != Application {
		if replaceAttachments {
			return Edited{}, ErrHistoryNotFound
		}
		return Edited{}, bots.ErrForbidden
	}
	// 原引用按既有创建规则持久化为小写UUIDv4，坏值不能在编辑时修复或清空。
	if original := m.OriginalReplyToMessageID; original != nil && (!idempotency.ValidKey(*original) || *original != strings.ToLower(*original)) {
		return Edited{}, ErrInvalid
	}
	if m.BotSeq < 1 || m.Revision < 1 || m.CreatedChangeSeq == nil || *m.CreatedChangeSeq < 1 ||
		m.CreatedAt.IsZero() || m.CreatedAt.UTC().Year() < 1 || m.CreatedAt.UTC().Year() > 9999 ||
		m.UpdatedAt.IsZero() || m.UpdatedAt.UTC().Year() < 1 || m.UpdatedAt.UTC().Year() > 9999 {
		return Edited{}, ErrInvalid
	}
	// typed Scan会把数字BLOB转为整数；保留字段必须先按SQLite原始类型验证，
	// 并保留精确原值以约束本次编辑之外的列和附件关联。
	expected, err := editStoredSnapshotTx(ctx, tx, in.BotID, id)
	if err != nil {
		return Edited{}, err
	}
	refs := m.AttachmentRefs
	if replaceAttachments {
		refs = replacement.attachments
	}
	// 回复本身不算内容。完整替换只以新附件为准。
	if in.Text == "" && len(in.Buttons) == 0 && len(refs) == 0 {
		return Edited{}, ErrInvalid
	}
	if m.Revision != in.ExpectedRevision {
		return Edited{}, ErrRevisionConflict
	}
	if m.Revision == math.MaxInt64 {
		return Edited{}, ErrRevisionExhausted
	}
	if replacement != nil {
		expected.reply = currentReply{present: true}
		if replacement.reply != nil {
			replyID := strings.ToLower(*replacement.reply)
			if err := r.ValidateReplyTx(ctx, tx, in.BotID, replyID); err != nil {
				return Edited{}, err
			}
			expected.reply.display = sql.NullString{String: replyID, Valid: true}
			expected.reply.live = expected.reply.display
		}
	}
	if replaceAttachments {
		if err := r.validateEditAttachmentsTx(ctx, tx, in.BotID, refs); err != nil {
			return Edited{}, err
		}
	}
	now := r.now().UTC()
	if now.IsZero() || now.Year() < 1 || now.Year() > 9999 {
		return Edited{}, ErrInvalid
	}
	// 显式revision条件与行数检查防止陈旧更新/触发器忽略被当成成功。
	if err := requireOne(tx.ExecContext(ctx, `UPDATE messages SET format=?,text=?,buttons_json=?,revision=?,updated_at=?
        WHERE id=? AND bot_id=? AND sender='application' AND revision=?`,
		in.Format, in.Text, string(buttons), m.Revision+1, now.Format(time.RFC3339Nano), id, in.BotID, m.Revision)); err != nil {
		return Edited{}, err
	}
	if replacement != nil {
		if err := requireOne(tx.ExecContext(ctx, `INSERT INTO message_reply_overrides(message_id,display_reply_id,live_reply_id)
			VALUES (?,?,?) ON CONFLICT(message_id) DO UPDATE SET
			display_reply_id=excluded.display_reply_id,live_reply_id=excluded.live_reply_id`,
			id, expected.reply.display, expected.reply.live)); err != nil {
			return Edited{}, err
		}
	}
	if replaceAttachments {
		if err := replaceEditAttachmentsTx(ctx, tx, id, len(expected.attachments), refs); err != nil {
			return Edited{}, err
		}
		expected.attachments = editAttachmentSnapshot(in.BotID, refs)
	}
	seq, err := changes.Append(ctx, tx, changes.Metadata{Type: changes.MessageUpsert, EntityID: id,
		Revision: m.Revision + 1, BotID: &m.BotID, CreatedAt: now})
	if err != nil {
		return Edited{}, err
	}
	// IGNORE 可以令 LastInsertId 沿用旧值，先核本次真实写入行数。
	var affected int64
	if err := tx.QueryRowContext(ctx, "SELECT changes()").Scan(&affected); err != nil {
		return Edited{}, err
	}
	if affected != 1 {
		return Edited{}, ErrAffectedRows
	}
	m.Format, m.Text, m.ButtonsJSON, m.Revision, m.UpdatedAt = in.Format, in.Text, buttons, m.Revision+1, now
	m.AttachmentRefs = refs
	m.applyCurrentReply(expected.reply)
	candidate := Edited{Message: m, LastChangeSeq: seq}
	if saveReceipt != nil {
		if seq <= *m.CreatedChangeSeq {
			return Edited{}, ErrAffectedRows
		}
		if err := saveReceipt(candidate); err != nil {
			return Edited{}, err
		}
	}
	// 回执写入也是事务的一部分，在它之后校验权限、changes 和精确业务快照。
	if err := bots.AuthorizeTx(ctx, tx, identity, in.BotID, bots.Edit); err != nil {
		return Edited{}, err
	}
	if editHasCallback(in.Buttons) {
		if err := bots.AuthorizeTx(ctx, tx, identity, in.BotID, bots.Claim); err != nil {
			return Edited{}, err
		}
	}
	var matching bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM changes WHERE change_seq=? AND type=? AND entity_id=? AND revision=? AND bot_id=? AND created_at=?)`,
		seq, string(changes.MessageUpsert), id, m.Revision, m.BotID, now.Format(time.RFC3339Nano)).Scan(&matching); err != nil {
		return Edited{}, err
	}
	if !matching {
		return Edited{}, ErrAffectedRows
	}
	expected.message[5], expected.message[6], expected.message[7], expected.message[8], expected.message[12] = m.Revision, in.Format, in.Text, string(buttons), now.Format(time.RFC3339Nano)
	current, err := editStoredSnapshotTx(ctx, tx, in.BotID, id)
	if err != nil {
		return Edited{}, err
	}
	if !reflect.DeepEqual(current, expected) {
		return Edited{}, ErrAffectedRows
	}
	if replaceAttachments {
		if err := r.validateEditAttachmentsTx(ctx, tx, in.BotID, refs); err != nil {
			return Edited{}, err
		}
	}
	return candidate, nil
}

// 只约束本消息行及其附件关联，不读写其他业务表。原始值保留NULL、文本字节、
// 创建时间表示和关联位置；回复覆盖独立于创建引用，只有完整替换入口能更新。
type editStoredSnapshot struct {
	message     [13]any
	attachments [][6]any
	reply       currentReply
}

func editStoredSnapshotTx(ctx context.Context, tx *sql.Tx, botID, id string) (editStoredSnapshot, error) {
	var snapshot editStoredSnapshot
	dest := make([]any, len(snapshot.message))
	for i := range snapshot.message {
		dest[i] = &snapshot.message[i]
	}
	if err := tx.QueryRowContext(ctx, `SELECT `+historyColumns+` FROM messages WHERE bot_id=? AND id=?`, botID, id).Scan(dest...); err != nil {
		return editStoredSnapshot{}, err
	}
	for i, value := range snapshot.message {
		switch i {
		case 2, 3, 5: // SQLite INTEGER，不能接受Scan可强转的BLOB/REAL或临时NULL。
			if n, ok := value.(int64); !ok || n < 1 {
				return editStoredSnapshot{}, ErrInvalid
			}
		case 9, 10: // live引用和original引用允许SQL NULL，不能把空文本当NULL。
			if value == nil {
				continue
			}
			fallthrough
		default:
			if _, ok := value.(string); !ok {
				return editStoredSnapshot{}, ErrInvalid
			}
		}
	}
	if live := snapshot.message[9]; live != nil && live != snapshot.message[10] {
		return editStoredSnapshot{}, ErrInvalid
	}
	reply, err := readCurrentReplyTx(ctx, tx, botID, id)
	if err != nil {
		return editStoredSnapshot{}, err
	}
	snapshot.reply = reply
	rows, err := tx.QueryContext(ctx, `SELECT r.attachment_id,r.kind,r.position,a.id,a.bot_id,a.kind
        FROM message_attachments r LEFT JOIN attachments a ON a.id=r.attachment_id
        WHERE r.message_id=? ORDER BY r.position,r.attachment_id`, id)
	if err != nil {
		return editStoredSnapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var link [6]any
		if err := rows.Scan(&link[0], &link[1], &link[2], &link[3], &link[4], &link[5]); err != nil {
			return editStoredSnapshot{}, err
		}
		for i, value := range link {
			if i == 2 {
				if position, ok := value.(int64); !ok || position < 0 || position >= 10 {
					return editStoredSnapshot{}, ErrInvalid
				}
			} else if text, ok := value.(string); !ok || text == "" {
				return editStoredSnapshot{}, ErrInvalid
			}
		}
		if link[0] != link[3] || link[4] != botID || link[1] != link[5] || (link[1] != "image" && link[1] != "file") || len(snapshot.attachments) >= 10 {
			return editStoredSnapshot{}, ErrInvalid
		}
		snapshot.attachments = append(snapshot.attachments, link)
	}
	if err := rows.Err(); err != nil {
		return editStoredSnapshot{}, err
	}
	if err := rows.Close(); err != nil {
		return editStoredSnapshot{}, err
	}
	return snapshot, nil
}
