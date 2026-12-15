package delivery

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestExpiryBoundedAndIndexed(t *testing.T) {
	f := setupClaim(t)
	ctx := t.Context()
	first := enqueue(t, f.store, f.bot.Bot.ID)
	now := first.Message.CreatedAt.Add(time.Second)
	leased, err := ownedClaim(ctx, f.store, f.identity, "consumer", 1, now)
	if err != nil || len(leased) != 1 {
		t.Fatal(err)
	}
	execClaim(t, f.store, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<102)
 INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,state,state_version,attempt,retry_generation,
 enqueue_seq,next_attempt_at,lease_consumer_id,lease_token_hash,lease_started_at,lease_until,lease_credential_generation)
 SELECT printf('11111111-1111-4111-8111-%012d',i),printf('22222222-2222-4222-8222-%012d',i),
 bot_id,payload_json,state,state_version,attempt,retry_generation,enqueue_seq+i,next_attempt_at,lease_consumer_id,randomblob(32),
 lease_started_at,lease_until,lease_credential_generation+(i=102)
 FROM n CROSS JOIN deliveries WHERE delivery_id=?`, leased[0].DeliveryID)
	end := leased[0].LeaseUntil
	for _, want := range []int{100, 102, 102} {
		out, err := ownedClaim(ctx, f.store, f.identity, "consumer", 1, end)
		if err != nil || len(out) != 0 {
			t.Fatal(err)
		}
		if err := f.other.Read(ctx, func(tx *sql.Tx) error {
			var n int
			if err := tx.QueryRow("SELECT count(*) FROM deliveries WHERE state='retry_wait' AND attempt=1").Scan(&n); err != nil {
				return err
			}
			if n != want {
				t.Fatalf("已超时 %d，预期 %d", n, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 大量就绪与大量未来数据分别走 FIFO 和时间范围索引。
	execClaim(t, f.store, `INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at)
 SELECT 'p-'||delivery_id,'p-'||event_id,bot_id,payload_json,enqueue_seq+200,next_attempt_at FROM deliveries`)
	check := func(sparse bool) {
		t.Helper()
		if err := f.store.Read(ctx, func(tx *sql.Tx) error {
			stamp := end.Add(time.Minute).Format(fixedUTC)
			bot := f.bot.Bot.ID
			plan := func(q string, args ...any) string {
				t.Helper()
				rows, err := tx.Query("EXPLAIN QUERY PLAN "+q, args...)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var lines []string
				for rows.Next() {
					var a, b, c int
					var detail string
					if err := rows.Scan(&a, &b, &c, &detail); err != nil {
						t.Fatal(err)
					}
					lines = append(lines, detail)
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				t.Log(lines)
				return strings.Join(lines, "\n")
			}
			expiry := plan(expiredQuery, bot, f.identity.Generation(), stamp)
			if !strings.Contains(expiry, "deliveries_expiry") || !strings.Contains(expiry, "lease_until<") || strings.Contains(expiry, "TEMP B-TREE") {
				t.Error("租约未走范围索引")
			}
			probe := plan(dueProbe, bot, "pending", stamp)
			if !strings.Contains(probe, "deliveries_due") || !strings.Contains(probe, "<expr><") {
				t.Error("探针未按时间定位")
			}
			q, args, err := dueQuery(ctx, tx, bot, stamp, 1)
			if err != nil {
				return err
			}
			p := plan(q, args...)
			if sparse {
				if strings.Count(p, "deliveries_due") != 2 || strings.Count(p, "<expr><") != 2 {
					t.Error("稀疏领取未按时间定位")
				}
			} else if strings.Count(p, "deliveries_pending") != 2 || strings.Contains(p, "TEMP B-TREE") {
				t.Error("积压领取未走 FIFO 归并")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(false)
	execClaim(t, f.store, "UPDATE deliveries SET next_attempt_at=? WHERE state IN ('pending','retry_wait') AND delivery_id NOT IN (?,?)", end.Add(time.Hour).Format(time.RFC3339Nano), leased[0].DeliveryID, "p-"+leased[0].DeliveryID)
	check(true)
}
