package attachments

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"

	"relaynest/server/internal/idempotency"
)

const purgeUploadTombstones = `DELETE FROM attachment_upload_tombstones WHERE (identity,key) IN
 (SELECT identity,key FROM attachment_upload_tombstones WHERE expires_at_ns<=? ORDER BY expires_at_ns LIMIT ?)`

// 作用域和键由主键隔离。各字段沿用 ready 重放时的逐字节比较语义，
// 用长度前缀明确字段边界；文件大小和摘要来自实际读取的字节。
func uploadDigest(in Input, size int64, sum []byte) [sha256.Size]byte {
	var buf []byte
	for _, value := range []string{in.BotID, in.Kind, in.Filename, in.MediaType} {
		buf = binary.BigEndian.AppendUint64(buf, uint64(len(value)))
		buf = append(buf, value...)
	}
	buf = binary.BigEndian.AppendUint64(buf, uint64(size))
	return sha256.Sum256(append(buf, sum...))
}

// 仅 ready 提交时才会写入 storage_key。即使 rename 已成功，未提交的
// staging 也没有这个标记，清理后应允许同键重试。
func retainUploadTx(ctx context.Context, tx *sql.Tx, id string, now time.Time) error {
	var in Input
	var size int64
	var sum []byte
	err := tx.QueryRowContext(ctx, `SELECT u.identity,u.key,a.bot_id,a.kind,a.filename,a.media_type,a.size,a.sha256
 FROM attachment_uploads u JOIN attachments a ON a.id=u.attachment_id
 WHERE a.id=? AND a.state='deleting' AND a.storage_key IS NOT NULL`, id).
		Scan(&in.Identity, &in.Key, &in.BotID, &in.Kind, &in.Filename, &in.MediaType, &size, &sum)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	expires := now.Add(7 * 24 * time.Hour).UnixNano()
	if len(sum) != sha256.Size || expires <= now.UnixNano() {
		return ErrFenced
	}
	digest := uploadDigest(in, size, sum)
	return one(tx.ExecContext(ctx, `INSERT INTO attachment_upload_tombstones(identity,key,digest,expires_at_ns)
 VALUES(?,?,?,?)`, in.Identity, strings.ToLower(in.Key), digest[:], expires))
}

type uploadTombstone struct {
	digest  [sha256.Size]byte
	expires int64
}

func lookupUploadTx(ctx context.Context, tx *sql.Tx, in Input) (*uploadTombstone, error) {
	var t uploadTombstone
	var digest []byte
	err := tx.QueryRowContext(ctx, `SELECT digest,expires_at_ns FROM attachment_upload_tombstones WHERE identity=? AND key=?`,
		in.Identity, strings.ToLower(in.Key)).Scan(&digest, &t.expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(digest) != len(t.digest) {
		return nil, ErrFenced
	}
	copy(t.digest[:], digest)
	return &t, nil
}

func (u *Uploader) replayTombstone(ctx context.Context, in Input, src io.Reader, limit int64, initial uploadTombstone) error {
	size, sum, err := readUpload(ctx, io.Discard, src, limit)
	if err != nil {
		return err
	}
	digest := uploadDigest(in, size, sum)
	// 读流期间可能撤权、过期或同键换代。必须复验，不能把已消费的流转为新上传。
	var result error
	err = u.write(ctx, func(tx *sql.Tx) error {
		current, err := lookupUploadTx(ctx, tx, in)
		if err != nil {
			return err
		}
		if current == nil || *current != initial || current.expires <= u.repo.now().UnixNano() {
			return ErrFenced
		}
		result = idempotency.ErrExpired
		if current.digest != digest {
			result = ErrConflict
		}
		return nil
	})
	if err != nil {
		return err
	}
	if result == nil {
		return ErrFenced
	}
	return result
}
