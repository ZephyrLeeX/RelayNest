package attachments_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"relaynest/server/internal/attachments"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/messages"
)

func downloadPath(f *downloadFixture, id string) string {
	f.t.Helper()
	var key string
	downloadOK(f.t, f.s.Read(f.t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT storage_key FROM attachments WHERE id=?", id).Scan(&key)
	}))
	return filepath.Join(filepath.Dir(f.cfg.Path), "files", key)
}

func checkDownloadRef(f *downloadFixture, key string, want bool) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 3*time.Second)
	defer cancel()
	downloadOK(f.t, f.other.Write(ctx, func(tx *sql.Tx) error {
		active, err := attachments.DownloadActiveTx(tx, key)
		if active != want {
			f.t.Errorf("活动下载 = %t，期望 %t", active, want)
		}
		return err
	}))
}

// 清理写事务与下载授权串行。下载先提交时，打开之前也必须已有引用。
func TestDownloadLeaseCleanupOrder(t *testing.T) {
	f := setupDownload(t)
	ctx := t.Context()
	id := f.upload().ID
	path := downloadPath(f, id)
	key := filepath.Base(path)
	d, err := attachments.NewDownloader(attachments.New(f.s), f.files, func() { t.Error("误报缺失") })
	downloadOK(t, err)
	cleanup := func(want bool) {
		downloadOK(t, f.other.Write(ctx, func(tx *sql.Tx) error {
			active, e := attachments.DownloadActiveTx(tx, key)
			if e != nil {
				return e
			}
			if active != want {
				return errors.New("清理时引用错误")
			}
			if active {
				return nil
			}
			_, e = tx.Exec("UPDATE attachments SET state='deleting' WHERE id=?", id)
			return e
		}))
	}
	write := func(ctx context.Context, fn func(*sql.Tx) error) error {
		if e := f.admin(ctx, fn); e != nil {
			return e
		}
		cleanup(true)
		return nil
	}
	downloadOK(t, d.Administrator(ctx, write, f.actor.Session.ID, id, func(a attachments.Attachment, r io.ReadSeeker) error {
		if a.StorageKey != "" || a.ID != id {
			t.Error("元数据错误")
		}
		_, err := r.Seek(1, io.SeekStart)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(r)
		if string(body) != "ody" {
			t.Error("读取错误")
		}
		return err
	}))
	cleanup(false)
	downloadOK(t, os.Remove(path))
	err = d.Administrator(ctx, f.admin, f.actor.Session.ID, id, unexpectedDownload(t))
	if !errors.Is(err, bots.ErrNotFound) {
		t.Fatal(err)
	}
	checkDownloadRef(f, key, false)
}

func TestDownloadLeaseConcurrentCascade(t *testing.T) {
	f := setupDownload(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ref := f.upload()
	path := downloadPath(f, ref.ID)
	key := filepath.Base(path)
	_, err := messages.New(f.s).CreateIdempotentApplication(ctx, f.identity, uuid.NewString(), messages.CreateRequest{Format: "plain", Attachments: []messages.AttachmentReference{ref}}, nil)
	downloadOK(t, err)
	files, err := attachments.OpenFiles(filepath.Dir(path))
	downloadOK(t, err)
	defer files.Close()
	missing := func() { t.Error("误报缺失") }
	bot, err := attachments.NewDownloader(attachments.New(f.other), files, missing)
	downloadOK(t, err)
	admin, err := attachments.NewDownloader(attachments.New(f.s), f.files, missing)
	downloadOK(t, err)
	started := make(chan struct{})
	resume := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- bot.Bot(ctx, f.other.Write, f.identity, ref.ID, func(a attachments.Attachment, r io.ReadSeeker) error {
			close(started)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-resume:
			}
			data, e := io.ReadAll(r)
			if e != nil {
				return e
			}
			if string(data) != "body" {
				return errors.New("读流失败")
			}
			return nil
		})
	}()
	select {
	case <-started:
	case e := <-result:
		t.Fatalf("未开始下载 %v", e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	checkDownloadRef(f, key, true)
	downloadOK(t, admin.Administrator(ctx, f.admin, f.actor.Session.ID, ref.ID, func(a attachments.Attachment, r io.ReadSeeker) error {
		// 两条流均存活时，原 Store 可继续写入并级联删除。
		downloadOK(t, f.s.Write(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec("DELETE FROM bots WHERE id=?", f.identity.BotID())
			if e != nil {
				return e
			}
			var n int
			e = tx.QueryRow("SELECT count(*) FROM attachments WHERE id=?", ref.ID).Scan(&n)
			if n != 0 {
				t.Error("附件未级联删除")
			}
			return e
		}))
		checkDownloadRef(f, key, true)
		return nil
	}))
	checkDownloadRef(f, key, true)
	close(resume)
	downloadOK(t, <-result)
	checkDownloadRef(f, key, false)
	downloadOK(t, f.s.Close())
	downloadOK(t, f.other.Close())
	f.open()
	checkDownloadRef(f, key, false)
	downloadOK(t, os.Remove(path))
}
