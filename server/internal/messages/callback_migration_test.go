package messages

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"relaynest/server/internal/storage"
	"relaynest/server/migrations"
)

func TestCallbackMigrationPreservesLeases(t *testing.T) {
	ctx := t.Context()
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "leased.sqlite")}
	attachmentOldEleven(t, cfg.Path, false)
	db, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	must := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	must("PRAGMA foreign_keys=ON")
	files, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	version := 11
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".sql") || name < "0012" || name >= "0018" {
			continue
		}
		sqlBytes, err := fs.ReadFile(migrations.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		must(string(sqlBytes))
		version++
		must("INSERT INTO schema_migrations VALUES(?,?,?,'old-ledger')", version, name, fmt.Sprintf("%x", sha256.Sum256(sqlBytes)))
	}
	if version != 17 {
		t.Fatal(version)
	}
	const legacy = `{ "type":"message.created","message":{"bot_id":"old-bot","sender":"administrator","text":"原文"} }`
	must(`INSERT INTO deliveries VALUES('d','e','old-bot',?,'leased',7,3,2,80,'next','consumer',zeroblob(32),'a','b',9)`, legacy)
	must(`INSERT INTO deliveries VALUES('pd','pe','old-bot',?,'pending',1,0,0,81,'later',NULL,NULL,NULL,NULL,NULL)`, legacy)
	// 制造重建完成后的冲突，验证迁移台账、原租约和原触发器整体回滚。
	must("CREATE INDEX interaction_attachment ON bots(name)")
	if s, err := storage.Open(ctx, cfg); err == nil {
		s.Close()
		t.Fatal("迁移冲突未回滚")
	}
	check := func(wantVersion int) {
		t.Helper()
		var n int
		for _, q := range []string{
			`SELECT count(*)=1 FROM deliveries WHERE delivery_id='d' AND event_id='e' AND bot_id='old-bot' AND state='leased'
 AND state_version=7 AND attempt=3 AND retry_generation=2 AND enqueue_seq=80 AND next_attempt_at='next'
 AND lease_consumer_id='consumer' AND lease_token_hash=zeroblob(32) AND lease_started_at='a' AND lease_until='b' AND lease_credential_generation=9`,
			`SELECT count(*)=1 FROM deliveries WHERE delivery_id='pd' AND event_id='pe' AND state='pending' AND enqueue_seq=81 AND next_attempt_at='later'`,
			`SELECT count(*)=4 FROM sqlite_schema WHERE name IN ('deliveries_pending','deliveries_lease_token_hash','deliveries_snapshot_immutable','idempotency_bot_delete')`,
			`SELECT count(*)=0 FROM pragma_foreign_key_check`,
			fmt.Sprintf("SELECT count(*)=%d FROM schema_migrations", wantVersion),
		} {
			if err := db.QueryRow(q).Scan(&n); err != nil || n != 1 {
				t.Fatal(q, err)
			}
		}
		if err := db.QueryRow("SELECT count(*) FROM deliveries WHERE payload_json=?", legacy).Scan(&n); err != nil || n != 2 {
			t.Fatal("快照变化", err)
		}
	}
	check(17)
	must("DROP INDEX interaction_attachment")
	s, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check(23)
}
