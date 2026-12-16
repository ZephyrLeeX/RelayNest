package attachments

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"relaynest/server/internal/storage"
)

func cleanupExec(t *testing.T, x *fixture, q string, args ...any) {
	t.Helper()
	if err := x.s.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
		t.Fatal(err)
	}
}
func cleanupCount(t *testing.T, x *fixture, q string, want int) {
	t.Helper()
	var got int
	if err := x.s.Read(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(&got) }); err != nil || got != want {
		t.Fatalf("%s: got %d want %d err %v", q, got, want, err)
	}
}
func cleanupRun(t *testing.T, x *fixture) {
	t.Helper()
	if next, err := x.r.CleanupBatch(t.Context(), x.f, ""); err != nil || next != "" {
		t.Fatal(next, err)
	}
}
func cleanupUpload(t *testing.T, x *fixture, in Input) Attachment {
	t.Helper()
	a, err := x.u.Upload(t.Context(), in, strings.NewReader("data"))
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func cleanupFile(t *testing.T, x *fixture, key string, exists bool) {
	t.Helper()
	_, err := x.f.root.Lstat(key)
	if (exists && err != nil) || (!exists && !errors.Is(err, os.ErrNotExist)) {
		t.Fatalf("%s exists=%t: %v", key, exists, err)
	}
}
func cleanupReopen(t *testing.T, x *fixture) *Repository {
	t.Helper()
	s, err := storage.Open(t.Context(), storage.Config{Path: x.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r := New(s)
	r.now = x.r.now
	return r
}

func TestCleanupBoundaryAndAttempts(t *testing.T) {
	x := setup(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	x.r.now = func() time.Time { return now }
	a := cleanupUpload(t, x, input())
	in := input()
	old := begin(t, x, in)
	if _, _, err := x.f.write(t.Context(), old.Token, strings.NewReader("half"), 10); err != nil {
		t.Fatal(err)
	}
	now = now.Add(x.r.lease)
	current := begin(t, x, in)
	if _, _, err := x.f.write(t.Context(), current.Token, strings.NewReader("full"), 10); err != nil {
		t.Fatal(err)
	}
	if err := x.f.publish(current.Token); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24*time.Hour - x.r.lease - time.Nanosecond)
	cleanupRun(t, x)
	keys := []string{a.StorageKey, old.Token + ".part", current.Token + ".ready"}
	for _, k := range keys {
		cleanupFile(t, x, k, true)
	}
	now = now.Add(time.Nanosecond)
	cleanupRun(t, x)
	cleanupFile(t, x, a.StorageKey, false)
	for _, k := range keys[1:] {
		cleanupFile(t, x, k, true)
	}
	now = now.Add(x.r.lease)
	cleanupRun(t, x)
	for _, k := range keys[1:] {
		cleanupFile(t, x, k, false)
	}
	for _, table := range []string{"attachments", "attachment_attempts", "attachment_uploads"} {
		cleanupCount(t, x, "SELECT count(*) FROM "+table, 0)
	}
	cleanupRun(t, x)
	// rename 后未提交 ready 的尝试不占墓碑。
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 1)
	cleanupUpload(t, x, in)
}

func TestCleanupAcrossStores(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	now := time.Now()
	x.r.now = func() time.Time { return now }
	in := input()
	a := cleanupUpload(t, x, in)
	b := cleanupUpload(t, x, input())
	staging := begin(t, x, input())
	now = now.Add(25 * time.Hour)
	cleanupExec(t, x, "UPDATE attachment_uploads SET lease_until=? WHERE attachment_id=?", now.Add(time.Minute).UnixMilli(), staging.Attachment.ID)
	r := cleanupReopen(t, x)
	release := holdDownload(b.StorageKey)
	defer func() {
		if release != nil {
			release()
		}
	}()
	gate := &gateReader{make(chan struct{}), make(chan struct{}), "data"}
	done := make(chan error, 1)
	go func() { _, err := x.u.Upload(ctx, in, gate); done <- err }()
	<-gate.entered
	defer func() {
		if gate.release != nil {
			close(gate.release)
			<-done
		}
	}()
	// 另一个 Store 的清理时钟已越过重放租期，进程内引用仍须保护。
	r.now = func() time.Time { return now.Add(25 * time.Hour) }
	if err := r.cleanupOne(ctx, x.f, a.ID); err != nil {
		t.Fatal(err)
	}
	r.now = x.r.now
	if _, err := r.CleanupBatch(ctx, x.f, ""); err != nil {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 3)
	cleanupFile(t, x, a.StorageKey, true)
	cleanupFile(t, x, b.StorageKey, true)
	close(gate.release)
	err := <-done
	gate.release = nil
	if err != nil {
		t.Fatal(err)
	}
	release()
	release = nil
	now = now.Add(time.Minute)
	for _, repo := range []*Repository{r, x.r} {
		go func() { _, err := repo.CleanupBatch(ctx, x.f, ""); done <- err }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 1)
	cleanupFile(t, x, a.StorageKey, true)
	now = now.Add(24*time.Hour - time.Minute)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
}

func TestCleanupCommitAndResume(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	in := input()
	a := cleanupUpload(t, x, in)
	now = now.Add(24 * time.Hour)
	cleanupExec(t, x, `CREATE TABLE parent(id INTEGER PRIMARY KEY);
 CREATE TABLE child(id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER fail_mark AFTER UPDATE OF state ON attachments BEGIN INSERT INTO child VALUES(1); END`)
	if _, err := x.r.CleanupBatch(t.Context(), x.f, ""); err == nil {
		t.Fatal("标记提交应失败")
	}
	cleanupFile(t, x, a.StorageKey, true)
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='ready'", 1)
	cleanupExec(t, x, `DROP TRIGGER fail_mark;
 CREATE TRIGGER fail_delete AFTER DELETE ON attachments BEGIN INSERT INTO child VALUES(1); END`)
	if _, err := x.r.CleanupBatch(t.Context(), x.f, ""); err == nil {
		t.Fatal("删除提交应失败")
	}
	cleanupFile(t, x, a.StorageKey, false)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 0)
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='deleting'", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_attempts", 1)
	if _, err := x.u.Upload(t.Context(), in, strings.NewReader("data")); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	cleanupExec(t, x, "DROP TRIGGER fail_delete")
	if err := x.s.Close(); err != nil {
		t.Fatal(err)
	}
	x.r = cleanupReopen(t, x)
	x.s = x.r.store
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_upload_tombstones", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
}

func TestCleanupSafePaths(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	a := cleanupUpload(t, x, input())
	now = now.Add(24 * time.Hour)
	external := filepath.Join(t.TempDir(), "external")
	path := filepath.Join(x.volume, a.StorageKey)
	if err := os.Rename(path, external); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, path); err != nil {
		t.Fatal(err)
	}
	cleanupExec(t, x, "UPDATE attachments SET storage_key='../external'")
	if _, err := x.r.CleanupBatch(t.Context(), x.f, ""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='ready'", 1)
	cleanupExec(t, x, "UPDATE attachments SET storage_key=?", a.StorageKey)
	if _, err := x.r.CleanupBatch(t.Context(), x.f, ""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='deleting'", 1)
	cleanupFile(t, x, a.StorageKey, true)
	if data, err := os.ReadFile(external); err != nil || string(data) != "data" {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
}

func TestCleanupReferences(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	message := cleanupUpload(t, x, input())
	ordinary := cleanupUpload(t, x, input())
	callback := cleanupUpload(t, x, input())
	cleanupExec(t, x, `INSERT INTO administrator VALUES(1,'admin','hash',1);
 INSERT INTO administrator_identity VALUES(1,'11111111-1111-4111-8111-111111111112');
 INSERT INTO messages(id,bot_id,bot_seq,sender,revision,format,text,buttons_json,created_at,updated_at)
 VALUES('11111111-1111-4111-8111-111111111111','bot',1,'application',3,'plain','edited','[]','then','now');
 INSERT INTO interaction_events VALUES('click','bot','11111111-1111-4111-8111-111111111111',2,'key','data',
 '11111111-1111-4111-8111-111111111112','phone','2026-01-01T00:00:00Z');
 INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at,state)
 VALUES('callback','click','bot','{"type":"button.callback","message_id":"11111111-1111-4111-8111-111111111111","message_revision":2,"button_id":"key","callback_data":"data","administrator_id":"11111111-1111-4111-8111-111111111112","device_id":"phone","created_at":"2026-01-01T00:00:00Z"}',1,'now','failed')`)
	cleanupExec(t, x, "INSERT INTO message_attachments VALUES('11111111-1111-4111-8111-111111111111',?,'file',0)", message.ID)
	cleanupExec(t, x, "INSERT INTO interaction_attachments VALUES('click',?)", callback.ID)
	cleanupExec(t, x, `INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at,state)
 VALUES('send','sent','bot',json_object('type','message.created','message',json_object('bot_id','bot','sender','administrator','attachments',json_array(json_object('id',?,'kind','file')))),2,'now','pending')`, ordinary.ID)
	now = now.Add(24 * time.Hour)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='ready'", 3)
	for _, a := range []Attachment{message, ordinary, callback} {
		cleanupFile(t, x, a.StorageKey, true)
	}
	cleanupExec(t, x, "DELETE FROM message_attachments; DELETE FROM deliveries")
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
}

func TestCleanupBounded(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	cleanupExec(t, x, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<4096)
 INSERT INTO attachments(id,bot_id,kind,filename,media_type,state,created_at)
 SELECT printf('%08d',i),'bot','file','f','text/plain','staging','2026-01-01T00:00:00Z' FROM n`)
	x.r.now = func() time.Time { return time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC) }
	next, err := x.r.CleanupBatch(ctx, x.f, "")
	if err != nil || next != fmt.Sprintf("%08d", cleanupBatch) {
		t.Fatal(next, err)
	}
	next, err = x.r.CleanupBatch(ctx, x.f, next)
	if err != nil || next != fmt.Sprintf("%08d", 2*cleanupBatch) {
		t.Fatal(next, err)
	}
	for range attemptBatch + 1 {
		cleanupExec(t, x, "INSERT INTO attachment_attempts VALUES(?,'00000001',1,'then')", uuid.NewString())
	}
	cleanupExec(t, x, "UPDATE attachments SET state='deleting' WHERE id='00000001'")
	if _, err := x.r.CleanupBatch(ctx, x.f, ""); err != nil {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachment_attempts", 1)
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='deleting'", 1)
	if _, err := x.r.CleanupBatch(ctx, x.f, ""); err != nil {
		t.Fatal(err)
	}
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 4095)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := x.r.CleanupBatch(cancelled, x.f, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestCleanupPlans(t *testing.T) {
	x := setup(t)
	for _, tc := range []struct {
		q        string
		args     []any
		searches int
	}{
		{purgeUploadTombstones, []any{0, cleanupBatch}, 2},
		{cleanupPage, []any{"", cleanupBatch}, 1},
		{cleanupAttempts, []any{"id", attemptBatch}, 1},
		{cleanupCheck, []any{0, "id"}, 5},
	} {
		if err := x.s.Read(t.Context(), func(tx *sql.Tx) error {
			rows, err := tx.Query("EXPLAIN QUERY PLAN "+tc.q, tc.args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			var plan string
			for rows.Next() {
				var n, p, v int
				var detail string
				if err := rows.Scan(&n, &p, &v, &detail); err != nil {
					return err
				}
				plan += detail + "\n"
			}
			if strings.Contains(plan, "SCAN ") || strings.Contains(plan, "TEMP B-TREE") || strings.Count(plan, "SEARCH ") != tc.searches {
				t.Error(plan)
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCleanupReplayLeaseAndRollback(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	in := input()
	a := cleanupUpload(t, x, in)
	now = now.Add(25 * time.Hour)
	replay := begin(t, x, in)
	if !replay.Replay {
		t.Fatal("未重放")
	}
	cleanupRun(t, x)
	now = now.Add(x.r.lease / 2)
	if err := x.r.Renew(t.Context(), replay); err != nil {
		t.Fatal(err)
	}
	now = now.Add(x.r.lease / 2)
	cleanupRun(t, x)
	cleanupFile(t, x, a.StorageKey, true)
	now = now.Add(x.r.lease / 2)
	if err := x.r.Renew(t.Context(), replay); !errors.Is(err, ErrFenced) {
		t.Fatal(err)
	}
	err := x.s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := x.r.CompleteTx(t.Context(), tx, replay, a.Size, a.SHA256)
		return err
	})
	if !errors.Is(err, ErrFenced) {
		t.Fatal(err)
	}
	now = now.Add(24*time.Hour - x.r.lease - time.Nanosecond)
	cleanupRun(t, x)
	cleanupFile(t, x, a.StorageKey, true)
	now = now.Add(time.Nanosecond)
	// 重放回滚后不能留下永久的进程内保护或已延长的租约。
	denied := errors.New("rollback")
	x.u.write = func(ctx context.Context, fn func(*sql.Tx) error) error {
		return x.s.Write(ctx, func(tx *sql.Tx) error {
			if err := fn(tx); err != nil {
				return err
			}
			return denied
		})
	}
	if _, err := x.u.Upload(t.Context(), in, strings.NewReader("data")); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	cleanupRun(t, x)
	cleanupFile(t, x, a.StorageKey, false)
}

func TestCleanupVolumeReplacement(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	a := cleanupUpload(t, x, input())
	now = now.Add(24 * time.Hour)
	if err := os.Rename(x.volume, x.volume+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(x.volume, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := x.r.CleanupBatch(t.Context(), x.f, ""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	cleanupFile(t, x, a.StorageKey, true)
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='ready'", 1)
}

func TestCleanupAfterCrossDayUpload(t *testing.T) {
	for _, mode := range []string{"retry", "replay"} {
		t.Run(mode, func(t *testing.T) {
			x := setup(t)
			now := time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
			x.r.now = func() time.Time { return now }
			in := input()
			var first Attachment
			if mode == "retry" {
				first = begin(t, x, in).Attachment
			} else {
				first = cleanupUpload(t, x, in)
			}
			now = now.Add(25 * time.Hour)
			// 在流已读完、完成事务尚未开始时推进时钟，区分开始与完成时间。
			writes := 0
			x.u.write = func(ctx context.Context, fn func(*sql.Tx) error) error {
				writes++
				if writes == 2 {
					now = now.Add(x.r.lease / 2)
				}
				return x.s.Write(ctx, fn)
			}
			a := cleanupUpload(t, x, in)
			if writes != 2 || a.ID != first.ID || a.CreatedAt != first.CreatedAt {
				t.Fatal(writes, a, first)
			}
			if err := x.s.Close(); err != nil {
				t.Fatal(err)
			}
			x.r = cleanupReopen(t, x)
			x.s = x.r.store
			completed := now
			for _, delta := range []time.Duration{time.Minute, 24*time.Hour - time.Nanosecond} {
				now = completed.Add(delta)
				cleanupRun(t, x)
				cleanupFile(t, x, a.StorageKey, true)
				cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='ready'", 1)
			}
			now = completed.Add(24 * time.Hour)
			cleanupRun(t, x)
			cleanupFile(t, x, a.StorageKey, false)
			cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
		})
	}
}

func TestCleanupSlowFailedUpload(t *testing.T) {
	x := setup(t)
	now := time.Now()
	x.r.now = func() time.Time { return now }
	x.r.lease = 14 * time.Hour
	in := input()
	old := begin(t, x, in)
	now = now.Add(25 * time.Hour)
	a := begin(t, x, in)
	for range 2 {
		now = now.Add(13 * time.Hour)
		if err := x.r.Renew(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	lastRenew := now
	now = now.Add(time.Minute)
	if err := x.r.Renew(t.Context(), old); !errors.Is(err, ErrFenced) {
		t.Fatal(err)
	}
	size, digest, err := x.f.write(t.Context(), a.Token, strings.NewReader("data"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.f.publish(a.Token); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("rollback")
	err = x.s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := x.r.CompleteTx(t.Context(), tx, a, size, digest); err != nil {
			return err
		}
		return denied
	})
	if !errors.Is(err, denied) {
		t.Fatal(err)
	}
	now = lastRenew.Add(24*time.Hour - time.Nanosecond)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachments WHERE state='staging'", 1)
	cleanupFile(t, x, a.Token+".ready", true)
	now = now.Add(time.Nanosecond)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
	cleanupFile(t, x, a.Token+".ready", false)
}
