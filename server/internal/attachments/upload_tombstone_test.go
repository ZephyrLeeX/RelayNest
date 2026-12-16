package attachments

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/idempotency"
)

func TestUploadTombstoneReopenAndExpiry(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	in := input()
	old := cleanupUpload(t, x, in)
	now = now.Add(24 * time.Hour)
	cleanupRun(t, x)
	if err := x.s.Close(); err != nil {
		t.Fatal(err)
	}
	x.r = cleanupReopen(t, x)
	x.s = x.r.store
	u, err := NewUploader(x.r, x.f, Limits{Image: 4, File: 4}, x.s.Write)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(7*24*time.Hour - time.Nanosecond)
	cleanupRun(t, x)
	in.Key = strings.ToUpper(in.Key)
	for _, tc := range []struct {
		field, body string
		want        error
	}{
		{"", "data", idempotency.ErrExpired}, {"", "date", ErrConflict}, {"", "", ErrConflict},
		{"bot", "data", ErrConflict}, {"kind", "data", ErrConflict}, {"filename", "data", ErrConflict}, {"mime", "data", ErrConflict},
		{"filename", "12345678", ErrTooLarge},
	} {
		other := in
		switch tc.field {
		case "bot":
			other.BotID += "2"
		case "kind":
			other.Kind = "image"
		case "filename":
			other.Filename += "2"
		case "mime":
			other.MediaType = "text/html"
		}
		src := &countReader{r: strings.NewReader(tc.body)}
		if _, err := u.Upload(t.Context(), other, src); !errors.Is(err, tc.want) || src.n != min(len(tc.body), 5) {
			t.Fatalf("%+v: read=%d err=%v", tc, src.n, err)
		}
	}
	for _, table := range []string{"attachments", "attachment_uploads", "attachment_attempts"} {
		cleanupCount(t, x, "SELECT count(*) FROM "+table, 0)
	}
	if files, err := os.ReadDir(x.volume); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}

	// 慢重放不持写锁。到期后同键重建时，旧请求不得复用新记录。
	gate := &gateReader{make(chan struct{}), make(chan struct{}), "data"}
	done := make(chan error, 1)
	go func() { _, err := u.Upload(t.Context(), in, gate); done <- err }()
	select {
	case <-gate.entered:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("未开始读取")
	}
	if _, err := u.Upload(t.Context(), in, strings.NewReader("data")); !errors.Is(err, idempotency.ErrExpired) {
		t.Error(err)
	}
	if files, err := os.ReadDir(x.volume); err != nil || len(files) != 0 {
		t.Error(files, err)
	}
	now = now.Add(time.Nanosecond)
	fresh, err := u.Upload(t.Context(), in, strings.NewReader("data"))
	close(gate.release)
	if err != nil || fresh.ID == old.ID || fresh.ID == "" {
		t.Fatal(fresh, err)
	}
	if err := <-done; !errors.Is(err, ErrFenced) {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 0)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_attempts", 1)
}

func TestUploadTombstoneBatch(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	cleanupExec(t, x, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
 INSERT INTO attachment_upload_tombstones SELECT 'administrator',printf('%036d',i),zeroblob(32),?+i FROM n`, cleanupBatch+2, now.UnixNano()-cleanupBatch-1)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 2)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 1)
}

func TestUploadTombstoneFailedInsert(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	in := input()
	a := cleanupUpload(t, x, in)
	now = now.Add(24 * time.Hour)
	cleanupExec(t, x, `CREATE TRIGGER reject_tombstone BEFORE INSERT ON attachment_upload_tombstones BEGIN SELECT RAISE(ABORT,'reject'); END`)
	if _, err := x.r.CleanupBatch(t.Context(), x.f, ""); err == nil {
		t.Fatal("未回滚")
	}
	cleanupFile(t, x, a.StorageKey, false)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_uploads", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_attempts", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 0)
	other := in
	other.Filename += "2"
	if _, err := x.u.Upload(t.Context(), other, strings.NewReader("data")); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	cleanupExec(t, x, "DROP TRIGGER reject_tombstone")
	now = now.Add(24 * time.Hour)
	cleanupRun(t, x)
	now = now.Add(7*24*time.Hour - time.Nanosecond)
	if _, err := x.u.Upload(t.Context(), in, strings.NewReader("data")); !errors.Is(err, idempotency.ErrExpired) {
		t.Fatal(err)
	}
	// 即使过期删除已执行，新建失败也必须回滚。
	now = now.Add(time.Nanosecond)
	rollback := errors.New("rollback")
	err := x.s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := x.r.BeginTx(t.Context(), tx, in); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
}

func TestUploadTombstoneAuthorizationCommitFailure(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	in := input()
	cleanupUpload(t, x, in)
	now = now.Add(24 * time.Hour)
	cleanupRun(t, x)
	cleanupExec(t, x, `CREATE TABLE bad_commit(id TEXT REFERENCES bots(id) DEFERRABLE INITIALLY DEFERRED)`)
	for _, failAt := range []int{1, 2} {
		calls := 0
		x.u.write = func(ctx context.Context, fn func(*sql.Tx) error) error {
			calls++
			return x.s.Write(ctx, func(tx *sql.Tx) error {
				if err := fn(tx); err != nil {
					return err
				}
				if calls == failAt {
					_, err := tx.Exec("INSERT INTO bad_commit VALUES('absent')")
					return err
				}
				return nil
			})
		}
		src := &countReader{r: strings.NewReader("data")}
		_, err := x.u.Upload(t.Context(), in, src)
		if err == nil || errors.Is(err, idempotency.ErrExpired) || calls != failAt || src.n != 4*(failAt-1) {
			t.Fatal(err, calls, src.n)
		}
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_attempts", 0)
}
