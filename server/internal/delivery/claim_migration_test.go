package delivery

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

const legacyEvent = `{ "type":"message.created", "message":{"id":"11111111-1111-4111-8111-111111111111","bot_id":"old-bot","sender":"administrator","text":"旧快照"} }`

func makeLegacyDeliveryDatabase(t *testing.T, filename string, collision bool) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,name TEXT NOT NULL,checksum TEXT NOT NULL,applied_at TEXT NOT NULL)")
	files, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	sums := make(map[string]string)
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".sql") || name >= "0017" {
			continue
		}
		data, err := fs.ReadFile(migrations.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		must(string(data))
		if strings.HasPrefix(name, "0005_") {
			if _, err := storage.InitInstanceIDTx(t.Context(), tx); err != nil {
				t.Fatal(err)
			}
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		sums[name] = sum
		must("INSERT INTO schema_migrations VALUES(?,?,?,'old-ledger')", len(sums), name, sum)
	}
	if len(sums) != 16 {
		t.Fatal("夹具应当由 16 条原迁移建立")
	}
	must("INSERT INTO bots(id,name,enabled,can_send,can_receive,version,bot_seq) VALUES('old-bot','old',1,1,1,1,0)")
	must(`INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,state_version,attempt,retry_generation,enqueue_seq,next_attempt_at)
		VALUES('old-delivery','old-event','old-bot',?,3,2,1,11,'2026-01-01T00:00:00Z')`, legacyEvent)
	must(`INSERT INTO idempotency(identity,operation,key,digest,message_id,delivery_id,result_json)
		VALUES('administrator','legacy','22222222-2222-4222-8222-222222222222',zeroblob(32),'unrelated','old-delivery','{}')`)
	if collision {
		must("CREATE INDEX deliveries_lease_token_hash ON bots(name)")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return sums
}

func TestClaimMigrationPreservesOldSnapshotAndTombstone(t *testing.T) {
	for _, collision := range []bool{false, true} {
		t.Run(fmt.Sprint(collision), func(t *testing.T) {
			cfg := storage.Config{Path: filepath.Join(t.TempDir(), "old.sqlite")}
			sums := makeLegacyDeliveryDatabase(t, cfg.Path, collision)
			if collision {
				if s, err := storage.Open(t.Context(), cfg); err == nil {
					s.Close()
					t.Fatal("索引名字冲突时迁移成功")
				}
				db, err := sql.Open("sqlite", cfg.Path)
				if err != nil {
					t.Fatal(err)
				}
				var migrationsCount, oldTrigger int
				var payload string
				if err := db.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&migrationsCount); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='idempotency_bot_delete'").Scan(&oldTrigger); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow("SELECT payload_json FROM deliveries").Scan(&payload); err != nil {
					t.Fatal(err)
				}
				if migrationsCount != 16 || oldTrigger != 1 || payload != legacyEvent {
					t.Fatal("迁移失败后出现部分持久化")
				}
				if _, err := db.Exec("DROP INDEX deliveries_lease_token_hash"); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			s, err := storage.Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Read(t.Context(), func(tx *sql.Tx) error {
				for name, want := range sums {
					var got, stamp string
					if err := tx.QueryRow("SELECT checksum,applied_at FROM schema_migrations WHERE name=?", name).Scan(&got, &stamp); err != nil {
						return err
					}
					if got != want || stamp != "old-ledger" {
						t.Fatalf("旧迁移台账改变: %s", name)
					}
				}
				var id, event, bot, payload, state, due string
				var version, attempt, generation, seq, noLease int
				err := tx.QueryRow(`SELECT delivery_id,event_id,bot_id,payload_json,state,state_version,attempt,retry_generation,
					enqueue_seq,next_attempt_at,lease_consumer_id IS NULL AND lease_token_hash IS NULL AND lease_started_at IS NULL
					AND lease_until IS NULL AND lease_credential_generation IS NULL FROM deliveries`).
					Scan(&id, &event, &bot, &payload, &state, &version, &attempt, &generation, &seq, &due, &noLease)
				if err != nil {
					return err
				}
				if id != "old-delivery" || event != "old-event" || bot != "old-bot" || payload != legacyEvent || state != "pending" ||
					version != 3 || attempt != 2 || generation != 1 || seq != 11 || due != "2026-01-01T00:00:00Z" || noLease != 1 {
					t.Fatal("旧待办原值被改写")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.Exec("UPDATE deliveries SET payload_json=json(payload_json)")
				return err
			}); err == nil {
				t.Fatal("旧快照不可变触发器失效")
			}
			execClaim(t, s, "DELETE FROM bots WHERE id='old-bot'")
			if err := s.Read(t.Context(), func(tx *sql.Tx) error {
				var remaining, tombstones int
				if err := tx.QueryRow("SELECT count(*) FROM deliveries").Scan(&remaining); err != nil {
					return err
				}
				if err := tx.QueryRow("SELECT count(*) FROM idempotency WHERE delivery_id='old-delivery' AND result_json IS NULL AND expired_at IS NOT NULL").Scan(&tombstones); err != nil {
					return err
				}
				if remaining != 0 || tombstones != 1 {
					t.Fatal("Bot 删除的原级联及回执墓碑失效")
				}
				rows, err := tx.Query("PRAGMA foreign_key_check")
				if err != nil {
					return err
				}
				defer rows.Close()
				if rows.Next() {
					t.Fatal("升级库外键异常")
				}
				return rows.Err()
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// 实际领取的资格表达式和排序取自 selectPendingTx；独立大积压探针也验证原查询。
func TestClaimMigrationUsesPendingFIFOIndex(t *testing.T) {
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "fifo.sqlite")}
	makeLegacyDeliveryDatabase(t, cfg.Path, false)
	store, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `EXPLAIN QUERY PLAN
			SELECT delivery_id,event_id,payload_json,state_version,attempt,retry_generation,enqueue_seq,next_attempt_at
			FROM deliveries WHERE bot_id=? AND state='pending'
			AND substr(next_attempt_at,1,19)||'.'||substr(
				CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
				|| '000000000',1,9)||'Z' <= ?
			ORDER BY enqueue_seq,delivery_id LIMIT ?`, "old-bot", "2026-01-01T00:00:00.000000000Z", 1)
		if err != nil {
			return err
		}
		defer rows.Close()
		var plan []string
		usesPendingIndex := false
		hasTemporarySort := false
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				return err
			}
			plan = append(plan, detail)
			usesPendingIndex = usesPendingIndex || strings.Contains(detail, "USING INDEX deliveries_pending (")
			hasTemporarySort = hasTemporarySort || strings.Contains(detail, "TEMP B-TREE")
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if !usesPendingIndex || hasTemporarySort {
			t.Fatalf("领取应由 pending FIFO 索引提供顺序: %v", plan)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
