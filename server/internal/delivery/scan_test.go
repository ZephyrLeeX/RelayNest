package delivery

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/bots"
)

func TestScanRotationAndPlan(t *testing.T) {
	f := setupClaim(t)
	bot := f.identity.BotID()
	seed := enqueue(t, f.store, bot)
	now := seed.Message.CreatedAt.Add(time.Hour).UTC()
	// 巨大旧代次和未来前缀、余下旧代次共占满一轮，下一轮才到当前代次。
	execClaim(t, f.store, "UPDATE bot_credentials SET generation=17 WHERE kind='api_token'")
	execClaim(t, f.store, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<8411)
 INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at,state,lease_consumer_id,
 lease_token_hash,lease_started_at,lease_until,lease_credential_generation)
 SELECT printf('11111111-1111-4111-8111-%012d',i),printf('22222222-2222-4222-8222-%012d',i),
 bot_id,payload_json,i,next_attempt_at,'leased','reader',randomblob(32),?1,
 CASE WHEN i BETWEEN 4097 AND 8192 THEN ?2 ELSE ?3 END,
 CASE WHEN i<=4096 THEN 1 WHEN i<=8192 THEN 2 ELSE min(17,i-8190) END
 FROM n CROSS JOIN deliveries WHERE delivery_id=?4`, now.Add(-initialLease).Format(fixedUTC), now.Add(1).Format(fixedUTC), now.Format(fixedUTC), seed.Delivery.DeliveryID)
	if err := f.store.Read(t.Context(), func(tx *sql.Tx) error {
		for _, q := range []struct {
			sql   string
			args  []any
			width string
		}{
			{nextGeneration, []any{bot, 1}, "2"},
			{nextBot, []any{bot}, "1"},
		} {
			plan := prefixPlan(t, tx, q.sql, q.args...)
			if !strings.Contains(plan, "SEARCH deliveries") || !strings.Contains(plan, "deliveries_expiry") || strings.Contains(plan, "TEMP B-TREE") {
				t.Fatal(plan)
			}
			rows, err := tx.Query("EXPLAIN "+q.sql, q.args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			seek := false
			for rows.Next() {
				var op string
				var p4 sql.NullString
				var skip any
				if err := rows.Scan(&skip, &op, &skip, &skip, &skip, &p4, &skip, &skip); err != nil {
					return err
				}
				if op == "SeekGT" && p4.String == q.width {
					seek = true
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if !seek {
				t.Fatalf("缺少 %s 列排他定位 %s", q.width, plan)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var cursor leaseGroup
	for _, n := range []int{0, 100, 100, 200, 200, 205} {
		if err := cursor.scan(t.Context(), f.other, now); err != nil {
			t.Fatal(err)
		}
		checkLease(t, f.store, `SELECT count(*)=? AND (SELECT count(*) FROM deliveries WHERE state='leased' AND lease_credential_generation<17)=8206
 FROM deliveries WHERE state='retry_wait' AND attempt=1`, n)
	}
}

func TestScanIsolatesFaultAndRechecksAuthority(t *testing.T) {
	f := setupClaim(t)
	ctx := t.Context()
	b, _, err := f.bots.Create(ctx, bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.bots.Authenticate(ctx, b.Bot.ID, bots.APIToken, b.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(time.Hour)
	for _, id := range []bots.Identity{f.identity, other} {
		enqueue(t, f.store, id.BotID())
		enqueue(t, f.store, id.BotID())
		if got, err := ownedClaim(ctx, f.store, id, "reader", 2, at); err != nil || len(got) != 2 {
			t.Fatal(err)
		}
	}
	execClaim(t, f.store, `CREATE TRIGGER fault AFTER UPDATE ON deliveries WHEN NEW.bot_id=(SELECT min(id) FROM bots)
 BEGIN UPDATE bots SET bot_seq=bot_seq WHERE id=NEW.bot_id; END`)
	var cursor leaseGroup
	scan := func() error { return cursor.scan(ctx, f.other, at.Add(initialLease)) }
	if !errors.Is(scan(), ErrUnavailable) {
		t.Fatal("额外写入应回滚")
	}
	checkLease(t, f.store, `SELECT (SELECT count(*) FROM deliveries WHERE state='leased' AND attempt=0)=2
 AND (SELECT count(*) FROM changes WHERE type='delivery.upsert' AND revision=3)=2
 AND count(*)=2 FROM deliveries WHERE bot_id=(SELECT max(id) FROM bots) AND state='retry_wait'`)
	execClaim(t, f.store, "DROP TRIGGER fault")
	for _, stmt := range []string{"UPDATE bots SET enabled=0", "UPDATE bots SET enabled=1,can_receive=0", "UPDATE bots SET can_receive=1; UPDATE bot_credentials SET generation=2 WHERE kind='api_token'"} {
		execClaim(t, f.store, stmt)
		if err := scan(); err != nil {
			t.Fatal(err)
		}
		checkLease(t, f.store, "SELECT count(*)=2 FROM deliveries WHERE state='leased' AND attempt=0 AND state_version=2")
	}
}

func TestScanConcurrentLeaseOperations(t *testing.T) {
	for _, op := range []string{"ack", "renew", "claim", "scan"} {
		t.Run(op, func(t *testing.T) {
			f := setupClaim(t)
			ctx := t.Context()
			at := enqueue(t, f.store, f.identity.BotID()).Message.CreatedAt
			out, err := ownedClaim(ctx, f.store, f.identity, "reader", 1, at)
			if err != nil || len(out) != 1 {
				t.Fatal(err)
			}
			c := out[0]
			req := LeaseRequest{c.DeliveryID, "reader", c.LeaseToken}
			start := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				<-start
				var cursor leaseGroup
				done <- cursor.scan(ctx, f.other, c.LeaseUntil)
			}()
			close(start)
			state, version, attempt := "retry_wait", 3, 1
			switch op {
			case "ack":
				_, err = ownedAck(ctx, f.store, f.identity, req, c.LeaseUntil.Add(-1))
				if err == nil {
					state, attempt = "acked", 0
				}
			case "renew":
				_, err = ownedRenew(ctx, f.store, f.identity, req, 120, c.LeaseUntil.Add(-1))
				if err == nil {
					state, attempt = "leased", 0
				}
			case "claim":
				out, err = ownedClaim(ctx, f.store, f.identity, "new", 1, c.LeaseUntil.Add(time.Minute))
				if err != nil || len(out) != 1 || out[0].Attempt != 2 || out[0].LeaseToken == c.LeaseToken {
					t.Error("重领失败", err)
				}
				state, version = "leased", 4
			case "scan":
				var cursor leaseGroup
				err = cursor.scan(ctx, f.store, c.LeaseUntil)
			}
			if e := <-done; e != nil {
				t.Fatal(e)
			}
			if err != nil && !errors.Is(err, ErrLeaseConflict) {
				t.Fatal(err)
			}
			checkLease(t, f.other, `SELECT state=? AND state_version=? AND attempt=? AND
 (SELECT count(*) FROM changes WHERE entity_id=delivery_id AND type='delivery.upsert')=state_version FROM deliveries`, state, version, attempt)
		})
	}
}
