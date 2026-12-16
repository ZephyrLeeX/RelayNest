package attachments

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"strings"
	"time"
)

const (
	cleanupBatch    = 32
	attemptBatch    = 16
	cleanupPage     = "SELECT id FROM attachments WHERE id>? ORDER BY id LIMIT ?"
	cleanupAttempts = "SELECT token FROM attachment_attempts WHERE attachment_id=? LIMIT ?"
	cleanupCheck    = `SELECT a.state,a.created_at,a.storage_key,u.last_activity_ns,
 EXISTS(SELECT 1 FROM message_attachments WHERE attachment_id=a.id)
 OR EXISTS(SELECT 1 FROM delivery_attachments WHERE attachment_id=a.id)
 OR EXISTS(SELECT 1 FROM interaction_attachments WHERE attachment_id=a.id)
 OR coalesce(u.lease_until>?,0)
 FROM attachments a LEFT JOIN attachment_uploads u ON u.attachment_id=a.id WHERE a.id=?`
)

// CleanupBatch 从空游标开始，返回下批游标，空值表示本轮结束。单项失败时
// 仍可沿游标继续。超多次尝试的附件分轮处理，失败或中断后从 deleting 恢复。
func (r *Repository) CleanupBatch(ctx context.Context, files *Files, after string) (string, error) {
	if files == nil || files.root == nil {
		return "", ErrInvalid
	}
	if err := files.CheckVolume(ctx); err != nil {
		return "", err
	}
	var ids []string
	err := r.store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		ids, err = cleanupKeys(ctx, tx, cleanupPage, after, cleanupBatch)
		return err
	})
	if err != nil {
		return "", err
	}
	var failures []error
	// 即便没有剩余附件，每批也按到期索引回收有限数量的墓碑。
	if err := r.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, purgeUploadTombstones, r.now().UnixNano(), cleanupBatch)
		return err
	}); err != nil {
		failures = append(failures, err)
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return "", errors.Join(append(failures, err)...)
		}
		if err := r.cleanupOne(ctx, files, id); err != nil {
			failures = append(failures, err)
		}
	}
	var next string
	if len(ids) == cleanupBatch {
		next = ids[len(ids)-1]
	}
	return next, errors.Join(failures...)
}

func cleanupKeys(ctx context.Context, tx *sql.Tx, q, key string, limit int) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (r *Repository) cleanupOne(ctx context.Context, files *Files, id string) error {
	var keys, tokens []string
	var marked bool
	// 分页结果只是线索。与下载登记、上传和消息绑定共用 SQLite 写锁，
	// 在同一事务重读所有保护，再关闭后续关联入口。
	err := r.store.Write(ctx, func(tx *sql.Tx) error {
		now := r.now()
		var state, created string
		var key sql.NullString
		var lastActivity sql.NullInt64
		var protected bool
		err := tx.QueryRowContext(ctx, cleanupCheck, now.UnixMilli(), id).Scan(&state, &created, &key, &lastActivity, &protected)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if protected || state == "missing" || uploadActive(id) {
			return nil
		}
		if state != "deleting" {
			born, err := time.Parse(time.RFC3339Nano, created)
			if err != nil || born.IsZero() {
				return ErrInvalid
			}
			// 无上传记录的附件仍按创建时间计算，时钟回拨不能提前回收。
			idleSince := born
			if lastActivity.Valid {
				// 仅在清理旧行时按主键读取升级时间，缺失时禁止提前回收。
				if lastActivity.Int64 == math.MinInt64 {
					if err := tx.QueryRowContext(ctx, "SELECT upgraded_at_ns FROM attachment_upload_upgrade WHERE id=1").Scan(&lastActivity.Int64); err != nil {
						return err
					}
				}
				if activity := time.Unix(0, lastActivity.Int64); activity.After(idleSince) {
					idleSince = activity
				}
			}
			if now.Before(idleSince.Add(24 * time.Hour)) {
				return nil
			}
		}
		if key.Valid {
			active, err := DownloadActiveTx(tx, key.String)
			if err != nil || active {
				return err
			}
			var foreign bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM attachment_attempts WHERE token=? AND attachment_id<>?)", strings.TrimSuffix(key.String, ".ready"), id).Scan(&foreign); err != nil {
				return err
			}
			if foreign {
				return ErrInvalid
			}
			keys = append(keys, key.String)
		} else if state == "ready" {
			return ErrInvalid
		}
		tokens, err = cleanupKeys(ctx, tx, cleanupAttempts, id, attemptBatch)
		if err != nil {
			return err
		}
		for _, token := range tokens {
			ready := token + ".ready"
			if !readyKey(ready) {
				return ErrInvalid
			}
			// 失败的尝试可能已经 rename。损坏的关系不能导致删除其他附件的文件。
			if ready != key.String {
				var owned bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM attachments WHERE storage_key=?)", ready).Scan(&owned); err != nil {
					return err
				}
				if owned {
					return ErrInvalid
				}
				active, err := DownloadActiveTx(tx, ready)
				if err != nil {
					return err
				}
				if active {
					return ErrActive
				}
				keys = append(keys, ready)
			}
			keys = append(keys, token+".part")
		}
		marked = true
		if state != "deleting" {
			return one(tx.ExecContext(ctx, "UPDATE attachments SET state='deleting' WHERE id=? AND state IN ('ready','staging')", id))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !marked {
		return nil
	}
	if err := files.unlinkBatch(ctx, keys); err != nil {
		return err
	}
	return r.store.Write(ctx, func(tx *sql.Tx) error {
		// 并行清理可先行完成，按原键幂等收尾。不可让级联删除遍历无界尝试。
		for _, token := range tokens {
			if _, err := tx.ExecContext(ctx, "DELETE FROM attachment_attempts WHERE attachment_id=? AND token=?", id, token); err != nil {
				return err
			}
		}
		var finish bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attachments WHERE id=? AND state='deleting')
 AND NOT EXISTS(SELECT 1 FROM attachment_attempts WHERE attachment_id=?)`, id, id).Scan(&finish); err != nil || !finish {
			return err
		}
		if err := retainUploadTx(ctx, tx, id, r.now()); err != nil {
			return err
		}
		return one(tx.ExecContext(ctx, "DELETE FROM attachments WHERE id=? AND state='deleting'", id))
	})
}

func (f *Files) unlinkBatch(ctx context.Context, keys []string) error {
	if err := f.CheckVolume(ctx); err != nil {
		return err
	}
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validFile(key) {
			return ErrInvalid
		}
		info, err := f.root.Lstat(key)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return ErrInvalid
		}
		if err := f.root.Remove(key); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	dir, err := f.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return err
	}
	return f.CheckVolume(ctx)
}
