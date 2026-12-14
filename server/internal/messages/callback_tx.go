package messages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"relaynest/server/internal/changes"
	"relaynest/server/internal/idempotency"
)

// 当前唯一管理员没有对外 UUID；在首次点击事务内生成，失败随交互一起回滚。
func (r *Repository) callbackAdministratorTx(ctx context.Context, tx *sql.Tx) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, "SELECT public_id FROM administrator_identity WHERE administrator=1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if id, err = r.uuid(); err != nil {
			return "", err
		}
		err = requireOne(tx.ExecContext(ctx, "INSERT INTO administrator_identity(administrator,public_id) VALUES(1,?)", id))
	}
	if err != nil {
		return "", err
	}
	if !idempotency.ValidKey(id) {
		return "", ErrAffectedRows
	}
	return id, nil
}

func (r *Repository) enqueueCallbackTx(ctx context.Context, tx *sql.Tx, m Message, device string, in CallbackRequest, value string) (CallbackReceipt, error) {
	admin, err := r.callbackAdministratorTx(ctx, tx)
	if err != nil {
		return CallbackReceipt{}, err
	}
	event, err := r.uuid()
	if err != nil {
		return CallbackReceipt{}, err
	}
	delivery, err := r.uuid()
	if err != nil {
		return CallbackReceipt{}, err
	}
	now := r.now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	payload, err := json.Marshal(callbackDeliveryEvent{Type: "button.callback", CallbackRequest: in, CallbackData: value, AdministratorID: admin, DeviceID: device, CreatedAt: now})
	if err != nil {
		return CallbackReceipt{}, err
	}
	if err = requireOne(tx.ExecContext(ctx, `INSERT INTO interaction_events
 (event_id,bot_id,message_id,message_revision,button_id,callback_data,administrator_id,device_id,created_at)
 VALUES(?,?,?,?,?,?,?,?,?)`, event, m.BotID, m.ID, m.Revision, in.ButtonID, value, admin, device, stamp)); err != nil {
		return CallbackReceipt{}, err
	}
	// 引用已在同一事务内核对 Bot 与 kind；只固定当时的附件，不依赖编辑后的当前关系。
	for _, ref := range m.AttachmentRefs {
		if err = requireOne(tx.ExecContext(ctx, `INSERT INTO interaction_attachments(event_id,attachment_id) VALUES(?,?)`, event, ref.ID)); err != nil {
			return CallbackReceipt{}, err
		}
	}
	seq, err := changes.Append(ctx, tx, changes.Metadata{Type: changes.DeliveryUpsert, EntityID: delivery, Revision: 1, BotID: &m.BotID, CreatedAt: now})
	if err != nil {
		return CallbackReceipt{}, err
	}
	// SQLite 触发器 IGNORE 时 LastInsertId 可能仍是上次插入的值，必须核对真实变更。
	if err = requireOne(tx.ExecContext(ctx, `INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at)
 SELECT ?,?,?,?,change_seq,created_at FROM changes
 WHERE change_seq=? AND type='delivery.upsert' AND entity_id=? AND bot_id=? AND revision=1 AND created_at=?`,
		delivery, event, m.BotID, string(payload), seq, delivery, m.BotID, stamp)); err != nil {
		return CallbackReceipt{}, err
	}
	return CallbackReceipt{CallbackRequest: in, EventID: event, DeliveryID: delivery, CallbackData: value, CreatedAt: now}, nil
}
