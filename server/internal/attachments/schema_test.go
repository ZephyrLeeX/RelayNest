package attachments

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/storage"
	"relaynest/server/migrations"
)

func historicalDB(t *testing.T, version int, seed string) (string, map[int]string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.sqlite")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	_, e = tx.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,name TEXT NOT NULL,checksum TEXT NOT NULL,applied_at TEXT NOT NULL)`)
	if e != nil {
		t.Fatal(e)
	}
	entries, e := fs.ReadDir(migrations.Files, ".")
	if e != nil {
		t.Fatal(e)
	}
	expected := map[int]string{}
	n := 0
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".sql" || n >= version {
			continue
		}
		n++
		b, e := fs.ReadFile(migrations.Files, entry.Name())
		if e != nil {
			t.Fatal(e)
		}
		if _, e = tx.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
		if n == 5 {
			if _, e = storage.InitInstanceIDTx(ctx, tx); e != nil {
				t.Fatal(e)
			}
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(b))
		expected[n] = sum
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(?,?,?,'old')`, n, entry.Name(), sum); e != nil {
			t.Fatal(e)
		}
	}
	if n != version {
		t.Fatal(n)
	}
	if seed != "" {
		if _, e = tx.Exec(seed); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	return path, expected
}

func TestUpgradeSevenMigrationsPreservesChecksums(t *testing.T) {
	ctx := t.Context()
	path, expected := historicalDB(t, 7, "")
	s, e := storage.Open(ctx, storage.Config{Path: path})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	e = s.Read(ctx, func(tx *sql.Tx) error {
		rows, e := tx.Query(`SELECT version,checksum FROM schema_migrations ORDER BY version`)
		if e != nil {
			return e
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			var v int
			var checksum string
			if e = rows.Scan(&v, &checksum); e != nil {
				return e
			}
			if v <= 7 && checksum != expected[v] {
				t.Fatalf("changed checksum %d", v)
			}
			count++
		}
		if count != 23 {
			t.Fatal(count)
		}
		return rows.Err()
	})
	if e != nil {
		t.Fatal(e)
	}
}

func TestUpgradeUploadRetention(t *testing.T) {
	path, _ := historicalDB(t, 22, `
 INSERT INTO bots(id,name,enabled,can_send,can_receive,version) VALUES('bot','test',1,1,1,1);
 INSERT INTO attachments(id,bot_id,kind,filename,media_type,state,created_at)
 VALUES('old','bot','file','test','text/plain','staging','2020-01-01T00:00:00Z');
 INSERT INTO attachment_uploads VALUES('bot:bot','11111111-1111-4111-8111-111111111111','old',3,'22222222-2222-4222-8222-222222222222',1);
 INSERT INTO attachment_attempts VALUES('22222222-2222-4222-8222-222222222222','old',3,'2020-01-01T00:00:00Z');`)
	before := time.Now()
	s, err := storage.Open(t.Context(), storage.Config{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	var ns, last int64
	err = s.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT last_activity_ns,upgraded_at_ns FROM attachment_uploads u JOIN attachments a ON a.id=u.attachment_id
 JOIN attachment_upload_upgrade ON attachment_upload_upgrade.id=1
 WHERE a.created_at='2020-01-01T00:00:00Z' AND u.generation=3 AND u.lease_until=1`).Scan(&last, &ns)
	})
	if closeErr := s.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || last != math.MinInt64 || ns < before.UnixNano() || ns > time.Now().Add(time.Second).UnixNano() {
		t.Fatal(last, ns, err)
	}
	s, err = storage.Open(t.Context(), storage.Config{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	files, err := OpenFiles(filepath.Join(t.TempDir(), "volume"))
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	x := &fixture{r: New(s), s: s, f: files}
	now := time.Unix(0, ns).Add(24*time.Hour - time.Nanosecond)
	x.r.now = func() time.Time { return now }
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_attempts", 1)
	now = now.Add(time.Nanosecond)
	cleanupRun(t, x)
	cleanupCount(t, x, "SELECT count(*) FROM attachment_uploads", 0)
	cleanupCount(t, x, "SELECT count(*) FROM attachments", 0)
}

func TestUpgradeUploadRetentionRollback(t *testing.T) {
	path, _ := historicalDB(t, 22, `
 INSERT INTO bots(id,name,enabled,can_send,can_receive,version) VALUES('bot','test',1,1,1,1);
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<50000)
 INSERT INTO attachments(id,bot_id,kind,filename,media_type,state,created_at)
 SELECT n,'bot','file','test','text/plain','staging','2020-01-01T00:00:00Z' FROM seq;
 INSERT INTO attachment_uploads SELECT 'bot:bot',printf('11111111-1111-4111-8111-%012d',id),id,3,id,1 FROM attachments;
 CREATE TRIGGER no_backfill BEFORE UPDATE ON attachment_uploads BEGIN SELECT RAISE(ABORT,'backfill'); END;
 CREATE TRIGGER reject_version BEFORE INSERT ON schema_migrations BEGIN SELECT RAISE(ABORT,'reject_version'); END;`)
	cfg := storage.Config{Path: path}
	if s, err := storage.Open(t.Context(), cfg); err == nil {
		s.Close()
		t.Fatal("未触发版本写入失败")
	} else if !strings.Contains(err.Error(), "reject_version") {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ok bool
	if err := db.QueryRow(`SELECT (SELECT max(version) FROM schema_migrations)=22
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('attachment_uploads') WHERE name='last_activity_ns')
 AND NOT EXISTS(SELECT 1 FROM sqlite_master WHERE name='attachment_upload_upgrade')`).Scan(&ok); err != nil || !ok {
		t.Fatal("迁移未回滚", err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_version"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM attachment_uploads WHERE last_activity_ns=?", int64(math.MinInt64)).Scan(&count); err != nil || count != 50000 {
		t.Fatal(count, err)
	}
	if _, err := db.Exec(`DROP TRIGGER no_backfill;
 INSERT INTO attachments(id,bot_id,kind,filename,media_type,state,created_at)
 VALUES('new','bot','file','test','text/plain','staging','2020-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	// 旧行首次重试遇到时钟回拨也不能缩短保护期。
	if _, err := db.Exec("UPDATE attachment_uploads SET last_activity_ns=max(last_activity_ns,1) WHERE attachment_id='1'"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT last_activity_ns=upgraded_at_ns FROM attachment_uploads,attachment_upload_upgrade WHERE attachment_id='1'`).Scan(&ok); err != nil || !ok {
		t.Fatal("旧行保护被缩短", err)
	}
	for _, bad := range []any{nil, "bad", 1.5, []byte{1}, int64(math.MinInt64)} {
		if _, err := db.Exec("UPDATE attachment_uploads SET last_activity_ns=? WHERE attachment_id='1'", bad); err == nil {
			t.Fatalf("接受非法活动时间 %v", bad)
		}
		if _, err := db.Exec(`INSERT INTO attachment_uploads VALUES('bot:bot','bad','new',1,'token',1,?)`, bad); err == nil {
			t.Fatalf("新行接受非法活动时间 %v", bad)
		}
	}
}
