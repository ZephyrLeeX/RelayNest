package attachments

import (
	"context"
	"database/sql"
	"io"
	"sync"
	"time"
)

// 单进程的不同 Store 共享登记。即使写流停顿超过租期或 Bot 级联
// 删除了元数据，清理仍可按附件 ID 或尝试 token 识别在途文件。
var uploads = struct {
	sync.Mutex
	refs map[string]int
}{refs: make(map[string]int)}

func holdUpload(a Attempt) func() {
	uploads.Lock()
	uploads.refs[a.Attachment.ID]++
	uploads.refs[a.Token]++
	uploads.Unlock()
	return func() {
		uploads.Lock()
		defer uploads.Unlock()
		for _, key := range []string{a.Attachment.ID, a.Token} {
			uploads.refs[key]--
			if uploads.refs[key] == 0 {
				delete(uploads.refs, key)
			}
		}
	}
}

func uploadActive(key string) bool {
	uploads.Lock()
	defer uploads.Unlock()
	return uploads.refs[key] > 0
}

// Uploader 不解释 HTTP/Bearer/实例头。write 每次须在同事务复核真实授权并提交。
type Uploader struct {
	repo   *Repository
	files  *Files
	limits Limits
	write  AuthorizedWrite
}

func NewUploader(repo *Repository, files *Files, limits Limits, write AuthorizedWrite) (*Uploader, error) {
	if repo == nil || repo.store == nil || files == nil || files.root == nil || write == nil {
		return nil, ErrInvalid
	}
	if _, e := limits.limit("file"); e != nil {
		return nil, e
	}
	return &Uploader{repo, files, limits, write}, nil
}
func (u *Uploader) Upload(ctx context.Context, in Input, src io.Reader) (Attachment, error) {
	if !in.valid() || src == nil {
		return Attachment{}, ErrInvalid
	}
	limit, e := u.limits.limit(in.Kind)
	if e != nil {
		return Attachment{}, e
	}
	var a Attempt
	var tombstone *uploadTombstone
	// 初次授权和幂等状态检查提交后才允许读流。命中墓碑时不创建尝试。
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	e = u.write(ctx, func(tx *sql.Tx) error {
		if release != nil || tombstone != nil {
			return ErrInvalid
		}
		var err error
		a, tombstone, err = u.repo.prepareUploadTx(ctx, tx, in)
		if err == nil && tombstone == nil {
			release = holdUpload(a)
		}
		return err
	})
	if e != nil {
		return Attachment{}, e
	}
	if release == nil && tombstone == nil {
		return Attachment{}, ErrInvalid
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// 对 HTTP Body/管道等可关闭流，取消或续租失败时主动解除阻塞读取。
	// 普通 io.Reader 无通用中断协议，调用方须保证其 Read 最终返回。
	stopRead := context.AfterFunc(streamCtx, func() {
		if closer, ok := src.(io.Closer); ok {
			_ = closer.Close()
		}
	})
	defer stopRead()
	if tombstone != nil {
		return Attachment{}, u.replayTombstone(streamCtx, in, src, limit, *tombstone)
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	// 流式期间不持事务；reader 暂停时仍续租，任意 Reader 的阻塞由调用方关闭来解除。
	go func() {
		interval := u.repo.lease / 3
		if interval <= 0 {
			interval = time.Millisecond
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				done <- nil
				return
			case <-streamCtx.Done():
				done <- streamCtx.Err()
				return
			case <-ticker.C:
				if err := u.repo.Renew(streamCtx, a); err != nil {
					cancel()
					done <- err
					return
				}
			}
		}
	}()
	size, digest, streamErr := u.files.write(streamCtx, a.Token, src, limit)
	close(stop)
	renewErr := <-done
	stopRead()
	cancel()
	if renewErr != nil {
		return Attachment{}, renewErr
	}
	if streamErr != nil {
		return Attachment{}, streamErr
	}
	if e = ctx.Err(); e != nil {
		return Attachment{}, e
	}
	if !a.Replay {
		if e = u.files.publish(a.Token); e != nil {
			return Attachment{}, e
		}
	}
	var candidate Attachment
	// 文件持久化后再授权并标 ready；DB 失败保留 staging 与文件恢复证据。
	e = u.write(ctx, func(tx *sql.Tx) error {
		var err error
		candidate, err = u.repo.CompleteTx(ctx, tx, a, size, digest)
		return err
	})
	if e != nil {
		return Attachment{}, e
	}
	if a.Replay {
		_ = u.files.root.Remove(a.Token + ".part")
	}
	return candidate, nil
}
