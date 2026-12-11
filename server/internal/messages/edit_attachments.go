package messages

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/idempotency"
)

func normalizeEditAttachments(refs []AttachmentReference) ([]AttachmentReference, error) {
	if len(refs) > 10 {
		return nil, ErrInvalid
	}
	out := make([]AttachmentReference, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if !idempotency.ValidKey(ref.ID) || (ref.Kind != "image" && ref.Kind != "file") {
			return nil, ErrInvalid
		}
		ref.ID = strings.ToLower(ref.ID)
		if seen[ref.ID] {
			return nil, ErrInvalid
		}
		seen[ref.ID] = true
		out = append(out, ref)
	}
	return out, nil
}

func (r *Repository) validateEditAttachmentsTx(ctx context.Context, tx *sql.Tx, botID string, refs []AttachmentReference) error {
	repo := attachments.New(r.store)
	for _, ref := range refs {
		attachment, err := repo.ReadyTx(ctx, tx, ref.ID)
		if errors.Is(err, attachments.ErrNotReady) || (err == nil && attachment.BotID != botID) {
			return ErrEditAttachmentUnavailable
		}
		if err != nil {
			return err
		}
		if attachment.ID != ref.ID || attachment.Kind != ref.Kind {
			return ErrInvalid
		}
	}
	return nil
}

// 关系完全替换但不处置文件或修改其他消息，投递保护由独立关系负责。
func replaceEditAttachmentsTx(ctx context.Context, tx *sql.Tx, messageID string, oldCount int, refs []AttachmentReference) error {
	deleted, err := tx.ExecContext(ctx, "DELETE FROM message_attachments WHERE message_id=?", messageID)
	if err != nil {
		return err
	}
	count, err := deleted.RowsAffected()
	if err != nil {
		return err
	}
	if count != int64(oldCount) {
		return ErrAffectedRows
	}
	for position, ref := range refs {
		if err := requireOne(tx.ExecContext(ctx,
			"INSERT INTO message_attachments(message_id,attachment_id,kind,position) VALUES(?,?,?,?)",
			messageID, ref.ID, ref.Kind, position)); err != nil {
			return err
		}
	}
	return nil
}

func editAttachmentSnapshot(botID string, refs []AttachmentReference) [][6]any {
	var rows [][6]any
	for i, ref := range refs {
		rows = append(rows, [6]any{ref.ID, ref.Kind, int64(i), ref.ID, botID, ref.Kind})
	}
	return rows
}
