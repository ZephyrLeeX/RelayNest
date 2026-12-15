package delivery

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/storage"
	"relaynest/server/migrations"
)

func prefixPlan(t *testing.T, tx *sql.Tx, query string, args ...any) string {
	t.Helper()
	rows, err := tx.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}

func TestIndexedDueMixedFIFO(t *testing.T) {
	f := setupClaim(t)
	bot := f.bot.Bot.ID
	ctx := t.Context()
	seed := enqueue(t, f.store, bot)
	now := time.Date(2026, 12, 15, 13, 15, 17, 123456789, time.UTC)
	// 同一序号、同一秒内有大量仅晚一纳秒的未来项。两状态各 101 项到期，
	// 跨时间前缀的顺序与入队顺序不同，同时覆盖相等边界及旧整秒格式。
	execClaim(t, f.store, "UPDATE deliveries SET next_attempt_at=?", now.Add(1).Format(time.RFC3339Nano))
	execClaim(t, f.store, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1202)
 INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at,state,attempt)
 SELECT printf('11111111-1111-4111-8111-%012d',i),printf('22222222-2222-4222-8222-%012d',i),
 bot_id,payload_json,9223372036854775807,
 CASE WHEN i<=1000 THEN next_attempt_at
 WHEN i=1001 THEN '1999-01-01T00:00:00Z'
 WHEN i=1002 THEN '2025-01-01T00:00:00Z'
 WHEN i=1003 THEN '2026-12-14T13:15:17Z'
 WHEN i=1004 THEN '2026-12-15T13:14:17Z'
 WHEN i=1005 THEN '2026-12-15T13:15:16Z'
 WHEN i=1006 THEN '2026-12-15T13:15:17.1Z'
 WHEN i=1007 THEN '2026-12-15T13:15:17.1234Z'
 WHEN i=1008 THEN ?1
 ELSE rtrim(printf('2026-12-15T13:15:17.123456%03d',1797-i),'0')||'Z' END,
 CASE WHEN i%2 THEN 'retry_wait' ELSE 'pending' END,1
 FROM n CROSS JOIN deliveries WHERE delivery_id=?2`, now.Format(time.RFC3339Nano), seed.Delivery.DeliveryID)
	if err := f.store.Read(ctx, func(tx *sql.Tx) error {
		stamp := now.Format(fixedUTC)
		start := ""
		for _, w := range dueWidths {
			plan := prefixPlan(t, tx, prefixQuery(w), bot, start, stamp[:w])
			if strings.Count(plan, "<expr>>? AND <expr><?") != 2 || strings.Count(plan, "<expr>=?") != 2 || strings.Contains(plan, "TEMP B-TREE") {
				t.Fatalf("前缀定位必须按范围跳跃并走索引取首项 %d: %s", w, plan)
			}
			start = stamp[:w]
		}
		for _, limit := range []int{1, 20, 100} {
			q, args, err := dueQuery(ctx, tx, bot, stamp, limit)
			if err != nil {
				return err
			}
			plan := prefixPlan(t, tx, q, args...)
			if strings.Count(plan, "<expr>=?") != limit || !strings.Contains(plan, "INTEGER PRIMARY KEY (rowid=?)") || strings.Count(plan, "TEMP B-TREE") > 1 {
				t.Fatalf("仅允许对归并后的有限结果排序: %s", plan)
			}
			out, err := selectPendingTx(ctx, tx, bot, limit, now)
			if err != nil {
				return err
			}
			if len(out) != limit {
				t.Fatalf("得到 %d 项，预期 %d", len(out), limit)
			}
			for j, job := range out {
				if job.id != fmt.Sprintf("11111111-1111-4111-8111-%012d", 1001+j) {
					t.Fatalf("第 %d 项顺序不符", j)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	execClaim(t, f.store, `CREATE TRIGGER due_interference AFTER UPDATE OF state ON deliveries
 BEGIN UPDATE deliveries SET next_attempt_at='unintended' WHERE delivery_id=NEW.delivery_id; END`)
	if out, err := ownedClaim(ctx, f.store, f.identity, "reader", 20, now); out != nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("额外写入未整批回滚: %v", err)
	}
	execClaim(t, f.store, "DROP TRIGGER due_interference")
	for _, want := range []int{100, 100, 2, 0} {
		out, err := ownedClaim(ctx, f.other, f.identity, "reader", 100, now)
		if err != nil || len(out) != want {
			t.Fatalf("重领得到 %d 项，预期 %d: %v", len(out), want, err)
		}
	}
}

func TestIndexedDueUpgrade(t *testing.T) {
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "upgrade.sqlite")}
	makeLegacyDeliveryDatabase(t, cfg.Path, false)
	db, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must("PRAGMA foreign_keys=ON")
	for i, name := range []string{"0017_delivery_pending_leases.sql", "0018_callback_events.sql", "0019_delivery_expiry.sql", "0020_delivery_attachment_refs.sql"} {
		data, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		must(string(data))
		must("INSERT INTO schema_migrations VALUES(?,?,?,'original')", 17+i, name, fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	must("CREATE INDEX deliveries_due_30 ON bots(name)")
	if s, err := storage.Open(t.Context(), cfg); err == nil {
		s.Close()
		t.Fatal("最后一条索引冲突未阻止升级")
	}
	var ok bool
	if err := db.QueryRow(`SELECT (SELECT count(*)=20 FROM schema_migrations)
 AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE tbl_name='deliveries' AND name GLOB 'deliveries_due_*')`).Scan(&ok); err != nil || !ok {
		t.Fatal("升级失败未完整回滚", err)
	}
	must("DROP INDEX deliveries_due_30")
	s, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Read(t.Context(), func(tx *sql.Tx) error {
		stamp := "2026-01-01T00:00:00.000000000Z"
		start := ""
		for _, w := range dueWidths {
			heads, descend, err := prefixHeads(t.Context(), tx, "old-bot", start, stamp[:w])
			if err != nil {
				return err
			}
			if w == len(stamp) {
				if len(heads) != 1 || heads[0].id != "old-delivery" || heads[0].seq != 11 {
					t.Fatal("旧投递回填错误")
				}
			} else if !descend {
				t.Fatal("旧投递前缀缺失", w)
			}
			start = stamp[:w]
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
