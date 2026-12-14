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
func (r *Repository) verifyCreateAttachmentsTx(ctx context.Context, tx *sql.Tx, scope idempotency.Scope, record idempotency.Record, out Created) error {
	m := out.Message
	snapshot, err := editStoredSnapshotTx(ctx, tx, m.BotID, m.ID)
	if err != nil {
		return err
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
		out.LastChangeSeq, string(changes.MessageUpsert), m.ID, m.BotID, m.CreatedAt.Format(time.RFC3339Nano)).Scan(&matching); err != nil {
		return err
	}
	if !matching {
		return ErrAffectedRows
	}
	saved, found, err := idempotency.LookupTx(ctx, tx, scope, record.Digest)
	if err != nil {
		return err
	}
	if !found || saved.MessageID != m.ID || saved.DeliveryID != nil || !bytes.Equal(saved.Result, record.Result) {
		return ErrAffectedRows
	}
	return nil
}
