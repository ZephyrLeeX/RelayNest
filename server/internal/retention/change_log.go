// Package retention 提供 SQLite 中的保留操作，由调用方管理事务和调度。
package retention

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"relaynest/server/internal/changes"
)

const changeLogBatchSize = 200

var (
	ErrInvalidRetention     = errors.New("retention: invalid change log retention")
	ErrChangeLogUnavailable = errors.New("retention: change log unavailable")
)

type ChangeLogPruneResult struct {
	Floor   changes.Sequence
	Deleted int
}

// PruneChangeLogTx 在调用方持有的短写事务内删过期事件前缀并原子推进 floor。
// 调用方应传播错误，仅在提交成功后使用返回的计数和水位。函数不读取全局历史设置。
func PruneChangeLogTx(ctx context.Context, tx *sql.Tx, now time.Time, retentionDays int64) (ChangeLogPruneResult, error) {
	if tx == nil {
		return ChangeLogPruneResult{}, changes.ErrInvalidTransaction
	}
	now = now.UTC()
	if ctx == nil || now.IsZero() || now.Year() < 1 || now.Year() > 9999 || retentionDays < 1 {
		return ChangeLogPruneResult{}, ErrInvalidRetention
	}
	if _, err := changes.Epoch(ctx, tx); err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	var epochType string
	var rawFloor any
	if err := tx.QueryRowContext(ctx, "SELECT typeof(sync_epoch),change_floor FROM system_state WHERE id=1").Scan(&epochType, &rawFloor); err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	floor, ok := rawFloor.(int64)
	if epochType != "text" || !ok || floor < 0 {
		return ChangeLogPruneResult{}, ErrChangeLogUnavailable
	}
	next, err := expiredChangeLogPrefix(ctx, tx, now, retentionDays, changes.Sequence(floor))
	if err != nil || next.Deleted == 0 {
		return next, err
	}

	// RowsAffected 只报告直接写入。记录同一连接的累计变更数以发现触发器的额外写入。
	var writesBefore int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&writesBefore); err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	removed, err := tx.ExecContext(ctx, "DELETE FROM changes WHERE change_seq>? AND change_seq<=?", floor, next.Floor)
	if err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	if count, err := removed.RowsAffected(); err != nil || count != int64(next.Deleted) {
		return ChangeLogPruneResult{}, ErrChangeLogUnavailable
	}
	updated, err := tx.ExecContext(ctx, "UPDATE system_state SET change_floor=? WHERE id=1 AND change_floor=?", next.Floor, floor)
	if err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	if count, err := updated.RowsAffected(); err != nil || count != 1 {
		return ChangeLogPruneResult{}, ErrChangeLogUnavailable
	}
	var keptPrefix bool
	var writesAfter int64
	if err := tx.QueryRowContext(ctx, "SELECT change_floor,EXISTS(SELECT 1 FROM changes WHERE change_seq<=?),total_changes() FROM system_state WHERE id=1",
		next.Floor).Scan(&rawFloor, &keptPrefix, &writesAfter); err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	if keptPrefix || rawFloor != int64(next.Floor) || writesAfter-writesBefore != int64(next.Deleted)+1 {
		return ChangeLogPruneResult{}, ErrChangeLogUnavailable
	}
	return next, nil
}

func expiredChangeLogPrefix(ctx context.Context, tx *sql.Tx, now time.Time, days int64, floor changes.Sequence) (ChangeLogPruneResult, error) {
	rows, err := tx.QueryContext(ctx, "SELECT change_seq,created_at FROM changes ORDER BY change_seq LIMIT ?", changeLogBatchSize)
	if err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	defer rows.Close()
	result := ChangeLogPruneResult{Floor: floor}
	for rows.Next() {
		var seq changes.Sequence
		var rawStamp any
		if err := rows.Scan(&seq, &rawStamp); err != nil {
			return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
		}
		stamp, ok := rawStamp.(string)
		if seq <= result.Floor || !ok || !strings.HasSuffix(stamp, "Z") {
			return ChangeLogPruneResult{}, ErrChangeLogUnavailable
		}
		created, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || created.IsZero() || created.Year() < 1 || created.Year() > 9999 {
			return ChangeLogPruneResult{}, ErrChangeLogUnavailable
		}
		// 先以秒与次秒精度算已过去整日，不将保留天数乘成 Duration。
		seconds := now.Unix() - created.Unix()
		if now.Nanosecond() < created.Nanosecond() {
			seconds--
		}
		// 时间可能逆序。越过任意存活事件删除更高序号，会使有效游标遇到未报告的缺口。
		if seconds/86400 < days {
			break
		}
		result.Floor = seq
		result.Deleted++
	}
	if err := rows.Err(); err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	if err := rows.Close(); err != nil {
		return ChangeLogPruneResult{}, fmt.Errorf("%w: %w", ErrChangeLogUnavailable, err)
	}
	return result, nil
}
