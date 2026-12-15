package delivery

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"relaynest/server/internal/storage"
	"relaynest/server/migrations"
)

func TestAckMigrationPreservesMissingAttachment(t *testing.T) {
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "legacy.sqlite")}
	makeLegacyDeliveryDatabase(t, cfg.Path, false)
	db, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must("PRAGMA foreign_keys=ON")
	for i, name := range []string{"0017_delivery_pending_leases.sql", "0018_callback_events.sql", "0019_delivery_expiry.sql", "0020_delivery_attachment_refs.sql", "0021_delivery_due.sql"} {
		data, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		must(string(data))
		must("INSERT INTO schema_migrations VALUES(?,?,?,'original')", 17+i, name, fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	must(`INSERT INTO attachments VALUES('a','old-bot','file','test','text/plain','file','ready',2,zeroblob(32),'then');
 INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at,state,attempt)
 VALUES('d','e','old-bot','{"type":"message.created","message":{"sender":"administrator","bot_id":"old-bot","attachments":[{"kind":"file","id":"a"}]}}',12,'then','failed',8);
 UPDATE attachments SET state='missing';
 CREATE TRIGGER delivery_ack_immutable BEFORE UPDATE ON bots BEGIN SELECT RAISE(ABORT,'collision'); END;`)
	verify := func(version int) {
		t.Helper()
		var intact bool
		err := db.QueryRow(`SELECT (SELECT count(*) FROM schema_migrations)=? AND NOT EXISTS(SELECT 1 FROM pragma_foreign_key_check)
 AND (SELECT count(*) FROM sqlite_schema WHERE name GLOB 'deliveries_due_[0-9]*')=8
 AND EXISTS(SELECT 1 FROM delivery_attachments JOIN deliveries USING(event_id)
 WHERE delivery_id='d' AND attachment_id='a' AND state='failed' AND attempt=8)`, version).Scan(&intact)
		if err != nil || !intact {
			t.Fatal(version, err)
		}
		if _, err := db.Exec("DELETE FROM delivery_attachments"); err == nil {
			t.Fatal("保护失效")
		}
	}
	if s, err := storage.Open(t.Context(), cfg); err == nil {
		s.Close()
		t.Fatal("迁移应失败")
	}
	verify(21)
	must("DROP TRIGGER delivery_ack_immutable")
	for range 2 {
		s, err := storage.Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		verify(22)
	}
}
