package messages

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"relaynest/server/internal/idempotency"
)

// 无覆盖行与存在的空行语义不同。可比较的值也用于编辑事务的提交前复核。
type currentReply struct {
	present bool
	display sql.NullString
	live    sql.NullString
}

func (m *Message) applyCurrentReply(reply currentReply) {
	m.currentReply = reply
	if reply.present {
		m.ReplyToMessageID = nil
		if reply.live.Valid {
			m.ReplyToMessageID = &reply.live.String
		}
	}
}

func readCurrentReplyTx(ctx context.Context, tx *sql.Tx, botID, messageID string) (currentReply, error) {
	var display, live, targetBot any
	err := tx.QueryRowContext(ctx, `SELECT o.display_reply_id,o.live_reply_id,target.bot_id
		FROM message_reply_overrides o LEFT JOIN messages target ON target.id=o.live_reply_id
		WHERE o.message_id=?`, messageID).Scan(&display, &live, &targetBot)
	if errors.Is(err, sql.ErrNoRows) {
		return currentReply{}, nil
	}
	if err != nil {
		return currentReply{}, err
	}
	reply := currentReply{present: true}
	if display != nil {
		id, ok := display.(string)
		if !ok || !idempotency.ValidKey(id) || id != strings.ToLower(id) {
			return currentReply{}, ErrInvalid
		}
		reply.display = sql.NullString{String: id, Valid: true}
	}
	if live != nil {
		if !reply.display.Valid || live != reply.display.String || targetBot != botID {
			return currentReply{}, ErrInvalid
		}
		reply.live = reply.display
	}
	return reply, nil
}
