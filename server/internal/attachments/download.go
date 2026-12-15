package attachments

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"

	"relaynest/server/internal/bots"
)

var (
	ErrAttachmentMissing   = errors.New("attachments: ATTACHMENT_MISSING")
	ErrDownloadUnavailable = errors.New("attachments: download unavailable")
)

// DownloadStream 在提交后同步执行，返回即关闭并释放引用。调用方须在取消和写失败时
// 及时返回，不得留存读取器。元数据已去掉存储键。
type DownloadStream func(Attachment, io.ReadSeeker) error

type Downloader struct {
	repo    *Repository
	files   *Files
	missing func()
}

// NewDownloader 要求提供不接收路径、身份或附件信息的缺件健康告警。
func NewDownloader(repo *Repository, files *Files, missing func()) (*Downloader, error) {
	if repo == nil || repo.store == nil || files == nil || files.root == nil || missing == nil {
		return nil, ErrInvalid
	}
	return &Downloader{repo, files, missing}, nil
}

// Bot 使用完成实例绑定校验的写事务。失败不得回退管理员身份。
func (d *Downloader) Bot(ctx context.Context, write AuthorizedWrite, identity bots.Identity, id string, stream DownloadStream) error {
	return d.download(ctx, write, func(tx *sql.Tx) (Attachment, error) {
		return d.repo.BotDownloadTx(ctx, tx, identity, id)
	}, stream)
}

// Administrator 的 write 必须封装同一 Android 会话的 WithAuthorizedWrite。
func (d *Downloader) Administrator(ctx context.Context, write AuthorizedWrite, sessionID, id string, stream DownloadStream) error {
	return d.download(ctx, write, func(tx *sql.Tx) (Attachment, error) {
		return d.repo.AdministratorDownloadTx(ctx, tx, sessionID, id)
	}, stream)
}

func (d *Downloader) download(ctx context.Context, write AuthorizedWrite, authorize func(*sql.Tx) (Attachment, error), stream DownloadStream) (err error) {
	if ctx == nil || write == nil || stream == nil {
		return ErrInvalid
	}
	var a Attachment
	var release func()
	// 会话续期、实例复核及提交仍可能失败，释放责任由最外层持有。
	defer func() {
		if release != nil {
			release()
		}
	}()
	err = write(ctx, func(tx *sql.Tx) error {
		if release != nil {
			return ErrInvalid
		}
		candidate, e := authorize(tx)
		if e != nil {
			return e
		}
		if !readyKey(candidate.StorageKey) || candidate.Size < 0 {
			return ErrDownloadUnavailable
		}
		a = candidate
		release = holdDownload(a.StorageKey)
		return nil
	})
	if err != nil {
		return err
	}
	if release == nil {
		return ErrInvalid
	}
	file, err := d.open(ctx, a)
	if err != nil {
		return err
	}
	defer func() {
		if e := file.Close(); e != nil && err == nil {
			err = ErrDownloadUnavailable
		}
	}()
	a.StorageKey = ""
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = stream(a, io.NewSectionReader(downloadReader{ctx, file}, 0, a.Size)); err != nil {
		return err
	}
	return ctx.Err()
}

func (d *Downloader) open(ctx context.Context, a Attachment) (*os.File, error) {
	if err := d.files.CheckVolume(ctx); err != nil {
		return nil, downloadFailure(ctx)
	}
	// Open 已检查 Lstat、普通文件及句柄身份。再次核对当前卷，避免将掉卷报为缺件。
	file, err := d.files.Open(a.StorageKey)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && d.files.CheckVolume(ctx) == nil {
			d.missing()
			return nil, ErrAttachmentMissing
		}
		return nil, downloadFailure(ctx)
	}
	info, err := file.Stat()
	if err != nil || info.Size() != a.Size || d.files.CheckVolume(ctx) != nil {
		_ = file.Close()
		return nil, downloadFailure(ctx)
	}
	return file, nil
}

func downloadFailure(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrDownloadUnavailable
}

// 隔离 os.PathError，同时限制读取不超过授权时的大小。
type downloadReader struct {
	ctx  context.Context
	file *os.File
}

func (r downloadReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.file.ReadAt(p, off)
	// SectionReader 已将请求裁到文件边界，底层提前 EOF 表示文件被截断。
	if err != nil {
		return n, downloadFailure(r.ctx)
	}
	return n, nil
}
