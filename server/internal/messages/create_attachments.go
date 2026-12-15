package messages

import (
	"bytes"
	"context"
	"database/sql"
	"slices"
	"time"

	"relaynest/server/internal/changes"
	"relaynest/server/internal/idempotency"
)

// 回调和幂等写入完成后，复核初始关联与回执。重放不再要求首版附件存在。
func (r *Repository) verifyCreateSnapshotTx(ctx context.Context, tx *sql.Tx, scope idempotency.Scope, record idempotency.Record, out Created) error {
	m := out.Message
	snapshot, err := editStoredSnapshotTx(ctx, tx, m.BotID, m.ID)
	if err != nil {
		return err
	}
	if scope.Operation == CreateWebhookMessage {
		var reply any
		if m.ReplyToMessageID != nil {
			reply = *m.ReplyToMessageID
		}
		stamp := m.CreatedAt.Format(time.RFC3339Nano)
		expected := [13]any{m.ID, m.BotID, m.BotSeq, int64(out.LastChangeSeq), string(m.Sender), m.Revision, m.Format, m.Text, string(m.ButtonsJSON), reply, reply, stamp, stamp}
		if snapshot.reply.present || snapshot.message != expected {
			return ErrAffectedRows
		}
	}
	if !slices.Equal(snapshot.attachments, editAttachmentSnapshot(m.BotID, out.Attachments)) {
		return ErrAffectedRows
	}
	if err := r.validateEditAttachmentsTx(ctx, tx, m.BotID, out.Attachments); err != nil {
		return err
	}
	var matching bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM changes WHERE change_seq=? AND type=? AND entity_id=? AND revision=1 AND bot_id=? AND created_at=?)`,
		m.CreatedChangeSeq, string(changes.MessageUpsert), m.ID, m.BotID, m.CreatedAt.Format(time.RFC3339Nano)).Scan(&matching); err != nil {
		return err
	}
	if !matching {
		return ErrAffectedRows
	}
	saved, found, err := idempotency.LookupTx(ctx, tx, scope, record.Digest)
	if err != nil {
		return err
	}
	if !found || saved.MessageID != m.ID || !bytes.Equal(saved.Result, record.Result) {
		return ErrAffectedRows
	}
	if scope.Operation == CreateClientMessage {
		d := out.Delivery
		if d == nil || saved.DeliveryID == nil || *saved.DeliveryID != d.DeliveryID || d.EnqueueSeq != out.LastChangeSeq {
			return ErrAffectedRows
		}
		// 0020 从不可变快照生成保护关系，漏写任一项须连同消息和回执一起回滚。
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM deliveries d JOIN changes c ON c.change_seq=d.enqueue_seq
 WHERE d.delivery_id=? AND d.event_id=? AND d.bot_id=? AND d.payload_json=?
 AND d.enqueue_seq=? AND d.state='pending' AND c.type=? AND c.entity_id=d.delivery_id
 AND c.bot_id=d.bot_id AND c.revision=1 AND c.created_at=?
 AND (SELECT count(*) FROM delivery_attachments WHERE event_id=d.event_id)=?)`,
			d.DeliveryID, d.EventID, m.BotID, string(d.PayloadJSON), d.EnqueueSeq, string(changes.DeliveryUpsert), m.CreatedAt.Format(time.RFC3339Nano), len(out.Attachments)).Scan(&matching); err != nil {
			return err
		}
		if !matching {
			return ErrAffectedRows
		}
	} else if saved.DeliveryID != nil || m.CreatedChangeSeq == nil || *m.CreatedChangeSeq != out.LastChangeSeq {
		return ErrAffectedRows
	}
	return nil
}
