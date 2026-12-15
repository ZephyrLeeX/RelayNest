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

func TestExpiryMigrationPreservesInteractionGraph(t *testing.T) {
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "old.sqlite")}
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
	for i, name := range []string{"0017_delivery_pending_leases.sql", "0018_callback_events.sql"} {
		data, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		must(string(data))
		must("INSERT INTO schema_migrations VALUES(?,?,?,'original')", 17+i, name, fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	const payload = `{ "type":"button.callback","message_id":"11111111-1111-4111-8111-111111111111","message_revision":2,"button_id":"key","callback_data":"数据","administrator_id":"11111111-1111-4111-8111-111111111112","device_id":"phone","created_at":"2026-01-01T00:00:00Z" }`
	must(`BEGIN;
 INSERT INTO administrator VALUES(1,'admin','hash',1);
 INSERT INTO administrator_identity VALUES(1,'11111111-1111-4111-8111-111111111112');
 INSERT INTO messages(id,bot_id,bot_seq,sender,revision,format,text,buttons_json,created_at,updated_at)
 VALUES('11111111-1111-4111-8111-111111111111','old-bot',1,'application',3,'plain','edited','[]','then','now');
 INSERT INTO attachments(id,bot_id,kind,filename,media_type,state,created_at)
 VALUES('file','old-bot','file','file','text/plain','missing','then');
 INSERT INTO interaction_events VALUES('click','old-bot','11111111-1111-4111-8111-111111111111',2,'key','数据',
 '11111111-1111-4111-8111-111111111112','phone','2026-01-01T00:00:00Z');
 INSERT INTO interaction_attachments VALUES('click','file');`)
	must(`INSERT INTO deliveries VALUES('lease','click','old-bot',?,'leased',5,2,1,12,'2026-01-01T00:00:00Z','reader',zeroblob(32),
 '2026-01-01T00:00:00.000000000Z','2026-01-01T00:02:00.000000000Z',4)`, payload)
	must("CREATE INDEX deliveries_expiry ON bots(name); COMMIT")
	verify := func(version int) {
		t.Helper()
		for _, q := range []string{
			fmt.Sprintf("SELECT count(*)=%d FROM schema_migrations", version),
			"SELECT count(*)=0 FROM pragma_foreign_key_check",
			"SELECT count(*)=1 FROM deliveries WHERE delivery_id='old-delivery' AND state='pending' AND attempt=2 AND retry_generation=1",
			`SELECT count(*)=1 FROM interaction_events e JOIN interaction_attachments a USING(event_id)
 JOIN deliveries d USING(event_id) WHERE e.event_id='click' AND e.bot_id='old-bot' AND e.message_revision=2 AND e.callback_data='数据'
 AND e.message_id='11111111-1111-4111-8111-111111111111' AND e.administrator_id='11111111-1111-4111-8111-111111111112'
 AND e.button_id='key' AND e.device_id='phone' AND e.created_at='2026-01-01T00:00:00Z' AND a.attachment_id='file'
 AND d.delivery_id='lease' AND d.bot_id='old-bot' AND d.state='leased' AND d.state_version=5 AND d.attempt=2 AND d.retry_generation=1
 AND d.enqueue_seq=12 AND d.next_attempt_at='2026-01-01T00:00:00Z' AND d.lease_consumer_id='reader'
 AND d.lease_token_hash=zeroblob(32) AND d.lease_started_at='2026-01-01T00:00:00.000000000Z'
 AND d.lease_until='2026-01-01T00:02:00.000000000Z' AND d.lease_credential_generation=4`,
			`SELECT count(*)=9 FROM sqlite_schema WHERE name IN ('interaction_parent','interaction_attachment','interaction_immutable',
 'interaction_protected','callback_delivery_snapshot','deliveries_snapshot_immutable','deliveries_lease_token_hash','deliveries_pending','idempotency_bot_delete')`,
		} {
			var ok bool
			if err := db.QueryRow(q).Scan(&ok); err != nil || !ok {
				t.Fatal(q, err)
			}
		}
		var raw string
		if err := db.QueryRow("SELECT payload_json FROM deliveries WHERE event_id='click'").Scan(&raw); err != nil || raw != payload {
			t.Fatal("快照变化", err)
		}
		for _, q := range []string{"DELETE FROM interaction_events", "UPDATE interaction_events SET callback_data='other'",
			"UPDATE deliveries SET payload_json=json(payload_json) WHERE event_id='click'",
			`INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at)
 SELECT 'extra','invalid',bot_id,payload_json,13,next_attempt_at FROM deliveries WHERE event_id='click'`} {
			if _, err := db.Exec(q); err == nil {
				t.Fatal("保护失效", q)
			}
		}
	}
	if s, err := storage.Open(t.Context(), cfg); err == nil {
		s.Close()
		t.Fatal("索引冲突未阻止迁移")
	}
	verify(18)
	must("DROP INDEX deliveries_expiry")
	s, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	verify(22)
	must("DELETE FROM bots WHERE id='old-bot'")
	var ok bool
	if err := db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM interaction_attachments) AND NOT EXISTS(SELECT 1 FROM interaction_events)
 AND NOT EXISTS(SELECT 1 FROM deliveries) AND EXISTS(SELECT 1 FROM idempotency WHERE delivery_id='old-delivery' AND expired_at IS NOT NULL AND result_json IS NULL)`).Scan(&ok); err != nil || !ok {
		t.Fatal("级联删除或墓碑失效", err)
	}
}
