package messages

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/storage"
	"relaynest/server/migrations"
)

const insertProtectedDelivery = `INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at)
 VALUES(?1,?1,'old-bot',?2,8,'now')`

const originalRef = `{"id":"22222222-2222-4222-8222-222222222222","kind":"file"}`

func attachmentSnapshot(refs string) string {
	return `{ "type":"message.created","message":{"id":"11111111-1111-4111-8111-111111111111","revision":1,"bot_id":"old-bot","sender":"administrator","attachments":` + refs + `}}`
}

func TestDeliveryAttachmentMigration(t *testing.T) {
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "old.sqlite")}
	attachmentOldEleven(t, cfg.Path, false)
	db, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(q, err)
		}
	}
	check := func(q string, args ...any) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(q, args...).Scan(&ok); err != nil || !ok {
			t.Fatal(q, err)
		}
	}
	must("PRAGMA foreign_keys=ON")
	version := 12
	names, err := migrations.Files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range names {
		name := entry.Name()
		if version > 19 || !strings.HasPrefix(name, fmt.Sprintf("%04d_", version)) {
			continue
		}
		data, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		must(string(data))
		must("INSERT INTO schema_migrations VALUES(?,?,?,'old-ledger')", version, name, fmt.Sprintf("%x", sha256.Sum256(data)))
		version++
	}
	check("SELECT count(*)=19 FROM schema_migrations")
	// 模拟当前版本已换附件，快照仍需旧文件。跨 Bot 的旧投递必须阻止整次迁移。
	must(`INSERT INTO bots(id,name,enabled,can_send,can_receive,version,bot_seq) VALUES('other','other',1,1,1,1,0);
 INSERT INTO attachments VALUES
 ('current','old-bot','file','new','text/plain','new','ready',2,zeroblob(32),'now'),
 ('other-file','other','file','other','text/plain','other','ready',2,zeroblob(32),'now'),
 ('bad','old-bot','file','bad','text/plain',NULL,'staging',NULL,NULL,'now');
 INSERT INTO message_attachments VALUES('11111111-1111-4111-8111-111111111111','current','file',0)`)
	snapshot := attachmentSnapshot("[" + originalRef + "]")
	must(insertProtectedDelivery, "original", snapshot)
	must(insertProtectedDelivery, "empty", attachmentSnapshot("[]"))
	foreign := attachmentSnapshot(`[{"id":"other-file","kind":"file"}]`)
	must(insertProtectedDelivery, "foreign", foreign)
	if s, err := storage.Open(t.Context(), cfg); err == nil {
		s.Close()
		t.Fatal("错误归属未阻止升级")
	}
	check("SELECT count(*)=19 FROM schema_migrations")
	check("SELECT count(*)=0 FROM sqlite_schema WHERE name LIKE 'delivery_attachment%' OR name='delivery_snapshot_attachments'")
	check("SELECT count(*)=3 FROM deliveries")
	must("DELETE FROM deliveries WHERE event_id='foreign'")
	reopen := func() {
		t.Helper()
		s, err := storage.Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	check("SELECT count(*)=20 FROM schema_migrations")
	check("SELECT payload_json=? FROM deliveries WHERE event_id='original'", snapshot)
	check("SELECT count(*)=1 AND min(attachment_id)='22222222-2222-4222-8222-222222222222' FROM delivery_attachments")
	must("DELETE FROM message_attachments")
	for _, invalid := range []string{foreign, attachmentSnapshot("null"), attachmentSnapshot("{}"), attachmentSnapshot("[null]"),
		attachmentSnapshot("[" + originalRef + "," + originalRef + "]"), attachmentSnapshot(`[` + originalRef + `,{"id":"bad","kind":"file"}]`),
		attachmentSnapshot(`[{"id":"current","kind":"image"}]`), attachmentSnapshot(`[{"id":"unknown","kind":"file"}]`)} {
		if _, err := db.Exec(insertProtectedDelivery, "invalid", invalid); err == nil {
			t.Fatal("非法附件被接受", invalid)
		}
	}
	check("SELECT count(*)=2 FROM deliveries")
	check("SELECT count(*)=1 FROM delivery_attachments")
	must(insertProtectedDelivery, "multi", attachmentSnapshot(`[`+originalRef+`,{"id":"current","kind":"file"}]`))
	check("SELECT count(*)=2 FROM delivery_attachments WHERE event_id='multi'")
	must("DELETE FROM deliveries WHERE event_id='multi'")
	must(insertProtectedDelivery, "new", snapshot)
	must("DELETE FROM deliveries WHERE event_id='original'")
	must("UPDATE deliveries SET state='leased',lease_consumer_id='reader',lease_token_hash=zeroblob(32),lease_started_at='a',lease_until='b',lease_credential_generation=1 WHERE event_id='new'")
	reopen()
	check("SELECT count(*)=1 FROM delivery_attachments JOIN deliveries USING(event_id) WHERE event_id='new' AND state='leased'")
	must("UPDATE deliveries SET state='retry_wait',lease_consumer_id=NULL,lease_token_hash=NULL,lease_started_at=NULL,lease_until=NULL,lease_credential_generation=NULL WHERE event_id='new'")
	check("SELECT count(*)=1 FROM delivery_attachments")
	must("UPDATE deliveries SET state='failed' WHERE event_id='new'")
	for _, q := range []string{
		"DELETE FROM delivery_attachments",
		"UPDATE delivery_attachments SET attachment_id='current'",
		"INSERT INTO delivery_attachments VALUES('empty','current')",
		"DELETE FROM attachments WHERE id IN (SELECT attachment_id FROM delivery_attachments)",
		"UPDATE attachments SET bot_id='other' WHERE bot_id='old-bot'",
		"UPDATE attachments SET state='deleting' WHERE bot_id='old-bot'",
	} {
		if _, err := db.Exec(q); err == nil {
			t.Fatal("保护失效", q)
		}
	}
	check("SELECT count(*)=1 FROM delivery_attachments")
	// 批量新投递不应反复扫描队列；清理可直接从附件反查。
	start := time.Now()
	must(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<2000)
 INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at)
 SELECT 'bulk-'||i,'bulk-'||i,'old-bot',?,i+8,'now' FROM n`, snapshot)
	t.Log("2000 次投递写入", time.Since(start))
	check("SELECT count(*)=2001 FROM delivery_attachments")
	var a, b, c int
	var plan string
	if err := db.QueryRow("EXPLAIN QUERY PLAN SELECT event_id FROM delivery_attachments WHERE attachment_id=?", "current").Scan(&a, &b, &c, &plan); err != nil || !strings.Contains(plan, "SEARCH") || !strings.Contains(plan, "delivery_attachments_attachment") {
		t.Fatal(plan, err)
	}
	must("DELETE FROM bots WHERE id='old-bot'")
	check("SELECT count(*)=0 FROM delivery_attachments")
	check("SELECT count(*)=0 FROM pragma_foreign_key_check")
}

func TestDeliveryAttachmentConcurrentCleanup(t *testing.T) {
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "race.sqlite")}
	attachmentOldEleven(t, cfg.Path, false)
	s, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db, err := sql.Open("sqlite", cfg.Path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const cleanup = "UPDATE attachments SET state='deleting'"
	for _, first := range []string{"enqueue", "cleanup"} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		snapshot := attachmentSnapshot("[" + originalRef + "]")
		if first == "enqueue" {
			_, err = tx.Exec(insertProtectedDelivery, "race", snapshot)
		} else {
			_, err = tx.Exec(cleanup)
		}
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		result := make(chan error, 1)
		go func() {
			close(started)
			if first == "enqueue" {
				_, err := db.Exec(cleanup)
				result <- err
			} else {
				_, err := db.Exec(insertProtectedDelivery, "race", snapshot)
				result <- err
			}
		}()
		<-started
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-result; err == nil || !strings.Contains(err.Error(), "delivery attachment") {
			t.Fatal(first, err)
		}
		if first == "enqueue" {
			if _, err := db.Exec("DELETE FROM deliveries WHERE event_id='race'"); err != nil {
				t.Fatal(err)
			}
		}
	}
	var ok bool
	if err := db.QueryRow(`SELECT state='deleting' AND NOT EXISTS(SELECT 1 FROM delivery_attachments)
 AND NOT EXISTS(SELECT 1 FROM deliveries) FROM attachments`).Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
}
