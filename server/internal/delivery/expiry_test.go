package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"

	"relaynest/server/internal/storage"
)

func TestExpiryThroughFailure(t *testing.T) {
	f := setupMixed(t)
	ctx := t.Context()
	click := enqueueClick(t, f, claimClick, "点击时的值")
	execClaim(t, f.store, "UPDATE deliveries SET retry_generation=2")
	claim := func(at time.Time, n int) []Claimed {
		t.Helper()
		out, err := ownedClaim(ctx, f.store, f.identity, "consumer", 1, at)
		if err != nil || len(out) != n {
			t.Fatalf("领取条数 %d，预期 %d，错误 %v", len(out), n, err)
		}
		return out
	}
	now := time.Now().UTC().Add(time.Second)
	var first Claimed
	tokens := map[string]bool{}
	for attempt := int64(1); attempt <= 8; attempt++ {
		c := claim(now, 1)[0]
		if attempt == 1 {
			first = c
		}
		if c.Attempt != attempt || c.DeliveryID != click.DeliveryID || c.EventID != click.EventID || c.RetryGeneration != 2 ||
			!bytes.Equal(c.Event, first.Event) || !c.LeaseUntil.Equal(now.Add(120*time.Second)) || tokens[c.LeaseToken] || c.LeaseToken == "" {
			t.Fatal("重投序号、租约或快照错误", attempt)
		}
		tokens[c.LeaseToken] = true
		claim(c.LeaseUntil.Add(-1), 0)
		claim(c.LeaseUntil, 0)
		var state, due string
		if err := f.other.Read(ctx, func(tx *sql.Tx) error {
			var n int64
			err := tx.QueryRow(`SELECT state,next_attempt_at,(SELECT count(*) FROM changes WHERE type='delivery.upsert'
 AND entity_id=delivery_id AND revision>1) FROM deliveries WHERE attempt=? AND state_version=?
 AND lease_consumer_id IS NULL AND lease_started_at IS NULL AND lease_until IS NULL AND lease_token_hash IS NULL
 AND lease_credential_generation IS NULL AND payload_json=?`, attempt, 2*attempt+1, string(first.Event)).Scan(&state, &due, &n)
			if err == nil && n != 2*attempt {
				t.Fatalf("变更数 %d", n)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if attempt == 8 {
			if state != "failed" || due != "" {
				t.Fatal("未耗尽")
			}
			claim(c.LeaseUntil.Add(48*time.Hour), 0)
			break
		}
		next, err := time.Parse(time.RFC3339Nano, due)
		base := 5 * time.Second << (attempt - 1)
		delay := next.Sub(c.LeaseUntil)
		if err != nil || state != "retry_wait" || delay < base*4/5 || delay > base*6/5 {
			t.Fatal(state, delay, err)
		}
		claim(next.Add(-1), 0)
		now = next
	}
	if d := retryDelay(99); d < 24*time.Minute || d > 30*time.Minute {
		t.Fatal(d)
	}
}

func TestExpiryRestartRaceAndFIFO(t *testing.T) {
	f := setupMixed(t)
	ctx := t.Context()
	event := enqueue(t, f.store, f.bot.Bot.ID)
	first, err := ownedClaim(ctx, f.store, f.identity, "disconnected", 1, event.Message.CreatedAt.Add(time.Second))
	if err != nil || len(first) != 1 {
		t.Fatal(err)
	}
	click := enqueueClick(t, f, claimClick, "回调")
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	type result struct {
		out []Claimed
		err error
	}
	results := make(chan result, 2)
	for _, consumer := range []string{"a", "b"} {
		s, err := storage.Open(ctx, f.cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		go func() {
			<-start
			out, err := ownedClaim(ctx, s, f.identity, consumer, 2, first[0].LeaseUntil.Add(time.Minute))
			results <- result{out, err}
		}()
	}
	close(start)
	var all []Claimed
	for range 2 {
		r := <-results
		if r.err != nil || len(r.out) == 1 {
			t.Fatal(r.err)
		}
		all = append(all, r.out...)
	}
	if len(all) != 2 || all[0].DeliveryID != first[0].DeliveryID || all[0].Attempt != 2 || all[0].LeaseToken == first[0].LeaseToken ||
		all[1].DeliveryID != click.DeliveryID || all[1].Attempt != 1 {
		t.Fatal("重启后混排领取错误")
	}
}

func TestExpiryRollback(t *testing.T) {
	for _, mode := range []string{"cancel", "change", "extra", "update", "claim", "version"} {
		t.Run(mode, func(t *testing.T) {
			f := setupClaim(t)
			event := enqueue(t, f.store, f.bot.Bot.ID)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			leased, err := ownedClaim(ctx, f.store, f.identity, "consumer", 1, event.Message.CreatedAt.Add(time.Second))
			if err != nil || len(leased) != 1 {
				t.Fatal(err)
			}
			switch mode {
			case "change":
				execClaim(t, f.store, `CREATE TRIGGER fault BEFORE INSERT ON changes WHEN NEW.revision=3 BEGIN SELECT RAISE(IGNORE); END`)
			case "extra":
				execClaim(t, f.store, `CREATE TRIGGER fault AFTER UPDATE ON deliveries BEGIN UPDATE deliveries SET attempt=4; END`)
			case "update":
				execClaim(t, f.store, `CREATE TRIGGER fault BEFORE UPDATE ON deliveries BEGIN SELECT RAISE(IGNORE); END`)
			case "claim":
				execClaim(t, f.store, `CREATE TRIGGER fault BEFORE UPDATE ON deliveries WHEN NEW.state='leased' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			case "version":
				execClaim(t, f.store, `UPDATE deliveries SET state_version=9223372036854775807`)
			}
			err = f.store.Write(ctx, func(tx *sql.Tx) error {
				now := leased[0].LeaseUntil
				if mode == "claim" {
					now = now.Add(time.Minute)
				}
				out, err := ClaimPendingTx(ctx, tx, f.identity, "consumer", 1, now)
				if len(out) != 0 {
					t.Fatal("意外候选")
				}
				if mode == "cancel" {
					if err != nil {
						t.Fatal(err)
					}
					cancel()
				}
				return err
			})
			if err == nil {
				t.Fatal("故障后提交")
			}
			if err := f.other.Read(t.Context(), func(tx *sql.Tx) error {
				var n int
				err := tx.QueryRow(`SELECT count(*) FROM deliveries WHERE state='leased' AND attempt=0 AND lease_until=?
 AND NOT EXISTS(SELECT 1 FROM changes WHERE type='delivery.upsert' AND revision>=3)`, leased[0].LeaseUntil.Format(fixedUTC)).Scan(&n)
				if n != 1 {
					t.Fatal("部分写入", n, err)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
