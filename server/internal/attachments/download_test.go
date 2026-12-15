package attachments_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/bots"
)

func unexpectedDownload(t *testing.T) attachments.DownloadStream {
	return func(attachments.Attachment, io.ReadSeeker) error {
		t.Error("不应进入下载流")
		return nil
	}
}

func TestDownloadLeaseRollbackMissing(t *testing.T) {
	f := setupDownload(t)
	ctx := t.Context()
	id := f.upload().ID
	path := downloadPath(f, id)
	key := filepath.Base(path)
	downloadOK(t, os.Remove(path))
	alarms := 0
	d, err := attachments.NewDownloader(attachments.New(f.s), f.files, func() { alarms++ })
	downloadOK(t, err)
	check := func(got, want error, n int) {
		t.Helper()
		if !errors.Is(got, want) || alarms != n {
			t.Fatalf("错误 %v，缺件告警 %d", got, alarms)
		}
		checkDownloadRef(f, key, false)
	}
	stream := unexpectedDownload(t)
	check(d.Bot(ctx, f.other.Write, f.identity, id, stream), bots.ErrNotFound, 0)
	rollback := errors.New("rollback")
	write := func(ctx context.Context, fn func(*sql.Tx) error) error {
		return f.admin(ctx, func(tx *sql.Tx) error {
			if e := fn(tx); e != nil {
				return e
			}
			active, e := attachments.DownloadActiveTx(tx, key)
			if e != nil || !active {
				t.Error("授权事务中缺少引用")
			}
			return rollback
		})
	}
	check(d.Administrator(ctx, write, f.actor.Session.ID, id, stream), rollback, 0)
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	write = func(ctx context.Context, fn func(*sql.Tx) error) error {
		e := f.admin(ctx, fn)
		cancel()
		return e
	}
	check(d.Administrator(canceled, write, f.actor.Session.ID, id, stream), context.Canceled, 0)
	check(d.Administrator(ctx, f.admin, f.actor.Session.ID, id, stream), attachments.ErrAttachmentMissing, 1)
	dir := filepath.Dir(path)
	downloadOK(t, os.Rename(dir, dir+"-old"))
	downloadOK(t, os.Mkdir(dir, 0700))
	check(d.Administrator(ctx, f.admin, f.actor.Session.ID, id, stream), attachments.ErrDownloadUnavailable, 1)
}

type failedDownloadWriter struct{}

func (failedDownloadWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDownloadLeaseStreamFailure(t *testing.T) {
	f := setupDownload(t)
	id := f.upload().ID
	path := downloadPath(f, id)
	d, err := attachments.NewDownloader(attachments.New(f.s), f.files, func() { t.Error("误报缺失") })
	downloadOK(t, err)
	run := func(ctx context.Context, stream attachments.DownloadStream, want error) {
		t.Helper()
		err := d.Administrator(ctx, f.admin, f.actor.Session.ID, id, stream)
		if err != want {
			t.Fatalf("错误 %v，期望 %v", err, want)
		}
		checkDownloadRef(f, filepath.Base(path), false)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run(ctx, func(a attachments.Attachment, r io.ReadSeeker) error {
		cancel()
		_, e := io.ReadAll(r)
		return e
	}, context.Canceled)
	run(t.Context(), func(a attachments.Attachment, r io.ReadSeeker) error {
		_, e := io.Copy(failedDownloadWriter{}, r)
		return e
	}, io.ErrClosedPipe)
	run(t.Context(), func(a attachments.Attachment, r io.ReadSeeker) error {
		downloadOK(t, os.Truncate(path, 1))
		_, e := io.ReadAll(r)
		return e
	}, attachments.ErrDownloadUnavailable)
	run(t.Context(), unexpectedDownload(t), attachments.ErrDownloadUnavailable)
}

func TestDownloadLeaseUnsafeFile(t *testing.T) {
	f := setupDownload(t)
	id := f.upload().ID
	path := downloadPath(f, id)
	key := filepath.Base(path)
	d, err := attachments.NewDownloader(attachments.New(f.s), f.files, func() { t.Error("误报缺失") })
	downloadOK(t, err)
	check := func() {
		t.Helper()
		err := d.Administrator(t.Context(), f.admin, f.actor.Session.ID, id, unexpectedDownload(t))
		if err != attachments.ErrDownloadUnavailable {
			t.Fatal(err)
		}
		checkDownloadRef(f, key, false)
	}
	part := strings.TrimSuffix(key, ".ready") + ".part"
	downloadOK(t, os.Rename(path, filepath.Join(filepath.Dir(path), part)))
	for _, invalid := range []string{part, "../" + key, "other.ready", strings.ToUpper(key)} {
		f.exec("UPDATE attachments SET storage_key=? WHERE id=?", invalid, id)
		check()
	}
	f.exec("UPDATE attachments SET storage_key=? WHERE id=?", key, id)
	downloadOK(t, os.Symlink(part, path))
	check()
	downloadOK(t, os.Remove(path))
	downloadOK(t, os.Mkdir(path, 0700))
	check()
}
