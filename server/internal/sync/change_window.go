package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"relaynest/server/internal/changes"
)

var (
	ErrInvalidChangePosition   = errors.New("sync: invalid change cursor position or limit")
	ErrChangeWindowReset       = errors.New("sync: change cursor requires reset")
	ErrChangeWindowUnavailable = errors.New("sync: change window unavailable")
)

// ChangePosition 是服务端已验证的游标状态，不负责令牌编码或授权验证。
type ChangePosition struct {
	Epoch         string
	HighWatermark changes.Sequence
	Position      changes.Sequence
	CycleComplete bool
}

type ChangeEvent struct {
	Sequence changes.Sequence
	Metadata changes.Metadata
}

type ChangeWindow struct {
	Events []ChangeEvent
	Next   ChangePosition
}

// ReadChangeWindowTx 在调用方已授权的快照中选择变更；实体投影必须使用同一事务。
// deviceID 来自当前已认证设备，仅用于筛掉其他设备的通知设置变更。
// nil position 从当前 epoch 的位置零开始，仍受保留 floor 约束。
func ReadChangeWindowTx(ctx context.Context, tx *sql.Tx, deviceID string, position *ChangePosition, limit int) (ChangeWindow, error) {
	if tx == nil {
		return ChangeWindow{}, changes.ErrInvalidTransaction
	}
	if deviceID == "" || limit < 1 || limit > 200 ||
		(position != nil && (position.Epoch == "" || position.Position < 0 ||
			position.Position > position.HighWatermark || (position.CycleComplete && position.Position != position.HighWatermark))) {
		return ChangeWindow{}, ErrInvalidChangePosition
	}

	epoch, err := changes.Epoch(ctx, tx)
	if err != nil {
		return ChangeWindow{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, err)
	}
	var epochType string
	var rawFloor any
	var last changes.Sequence
	err = tx.QueryRowContext(ctx, `SELECT typeof(sync_epoch), change_floor, COALESCE((SELECT max(change_seq) FROM changes), 0)
		FROM system_state WHERE id = 1`).Scan(&epochType, &rawFloor, &last)
	if err != nil {
		return ChangeWindow{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, err)
	}
	// database/sql 可以把 BLOB 转成 string，UUID 合法仍需验证原 SQLite 类型。
	if epochType != "text" {
		return ChangeWindow{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, changes.ErrInvalidEpoch)
	}
	floor, ok := rawFloor.(int64)
	if !ok || floor < 0 || last < 0 {
		return ChangeWindow{}, ErrChangeWindowUnavailable
	}
	// 当保留清理删除了全部日志时，逻辑水位仍至少为已清理的位置。
	latest := max(last, changes.Sequence(floor))
	next := ChangePosition{Epoch: epoch, HighWatermark: latest}
	if position != nil {
		if position.Epoch != epoch {
			return ChangeWindow{}, ErrChangeWindowReset
		}
		if position.HighWatermark > latest {
			return ChangeWindow{}, ErrChangeWindowUnavailable
		}
		next.Position = position.Position
		if !position.CycleComplete {
			next.HighWatermark = position.HighWatermark
		}
	}
	if next.Position < changes.Sequence(floor) {
		return ChangeWindow{}, ErrChangeWindowReset
	}

	rows, err := tx.QueryContext(ctx, `SELECT change_seq, type, entity_id, revision, bot_id, created_at
		FROM changes WHERE change_seq > ? AND change_seq <= ?
		AND (type <> ? OR entity_id = ?)
		ORDER BY change_seq LIMIT ?`,
		next.Position, next.HighWatermark, changes.DeviceNotificationsUpdated, deviceID, limit+1)
	if err != nil {
		return ChangeWindow{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, err)
	}
	defer rows.Close()
	window := ChangeWindow{Events: make([]ChangeEvent, 0, limit), Next: next}
	window.Next.CycleComplete = true
	for rows.Next() {
		if len(window.Events) == limit {
			window.Next.CycleComplete = false
			break
		}
		event, err := scanChangeEvent(rows)
		if err != nil {
			return ChangeWindow{}, err
		}
		window.Events = append(window.Events, event)
		window.Next.Position = event.Sequence
	}
	if err := rows.Err(); err != nil {
		return ChangeWindow{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, err)
	}
	if err := rows.Close(); err != nil {
		return ChangeWindow{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, err)
	}
	if window.Next.CycleComplete {
		// 尾部可以只有已过滤的其他设备事件，完成位置仍应到达本轮 H。
		window.Next.Position = window.Next.HighWatermark
	}
	return window, nil
}

func scanChangeEvent(row *sql.Rows) (ChangeEvent, error) {
	var event ChangeEvent
	var rawType, rawID, rawRevision, rawBot, rawCreated any
	if err := row.Scan(&event.Sequence, &rawType, &rawID, &rawRevision, &rawBot, &rawCreated); err != nil {
		return ChangeEvent{}, fmt.Errorf("%w: %w", ErrChangeWindowUnavailable, err)
	}
	kind, typeOK := rawType.(string)
	id, idOK := rawID.(string)
	revision, revisionOK := rawRevision.(int64)
	stamp, stampOK := rawCreated.(string)
	event.Metadata.Type = changes.Type(kind)
	if event.Sequence <= 0 || !typeOK || event.Metadata.Type.ProjectionKeys() == nil ||
		!idOK || id == "" || !revisionOK || revision < 1 || !stampOK || !strings.HasSuffix(stamp, "Z") {
		return ChangeEvent{}, ErrChangeWindowUnavailable
	}
	created, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || created.IsZero() || created.Year() < 1 {
		return ChangeEvent{}, ErrChangeWindowUnavailable
	}
	if rawBot != nil {
		bot, ok := rawBot.(string)
		if !ok || bot == "" {
			return ChangeEvent{}, ErrChangeWindowUnavailable
		}
		event.Metadata.BotID = &bot
	}
	event.Metadata.EntityID = id
	event.Metadata.Revision = revision
	event.Metadata.CreatedAt = created
	return event, nil
}
