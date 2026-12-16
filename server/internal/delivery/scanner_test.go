package delivery

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

func TestScannerRestartAndRetry(t *testing.T) {
	f := setupClaim(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := enqueue(t, f.store, f.identity.BotID()).Message.CreatedAt
	jobs, err := ownedClaim(ctx, f.store, f.identity, "consumer", 1, now)
	if err != nil || len(jobs) != 1 {
		t.Fatal(err)
	}
	execClaim(t, f.store, `CREATE TRIGGER fault BEFORE INSERT ON changes BEGIN SELECT RAISE(IGNORE); END`)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(ctx, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	scanner := NewScanner(db)
	scanner.now = func() time.Time { return jobs[0].LeaseUntil }
	var rounds, failures int
	scanner.after = func(d time.Duration) <-chan time.Time {
		rounds++
		if d != 5*time.Second || failures != 1 {
			t.Fatal(d, failures)
		}
		if rounds == 1 {
			checkLease(t, db, "SELECT state='leased' AND attempt=0 FROM deliveries")
			execClaim(t, db, "DROP TRIGGER fault")
			tick := make(chan time.Time, 1)
			tick <- now
			return tick
		}
		checkLease(t, db, "SELECT state='retry_wait' AND attempt=1 AND state_version=3 FROM deliveries")
		cancel()
		return nil
	}
	err = scanner.Run(ctx, func(err error) {
		failures++
		if err != ErrUnavailable || scanner.Run(ctx, nil) != ErrUnavailable {
			t.Fatal("错误泄露或循环重入")
		}
	})
	if !errors.Is(err, context.Canceled) || rounds != 2 || scanner.running.Load() {
		t.Fatal(rounds, err)
	}
	if err := scanner.Run(ctx, nil); !errors.Is(err, context.Canceled) || rounds != 2 {
		t.Fatal(err)
	}
}

func TestScanMixedExhaustionWithoutWake(t *testing.T) {
	f := setupMixed(t)
	ctx, bot := t.Context(), f.identity.BotID()
	const file = "51111111-1111-4111-8111-111111111111"
	execClaim(t, f.store, `INSERT INTO attachments VALUES(?,?,'file','test','text/plain','ready-file','ready',2,zeroblob(32),'now')`, file, bot)
	if err := f.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := messages.New(f.store).CreateIdempotentAdministratorTx(ctx, tx, bot, claimAgain, messages.CreateRequest{Format: "plain", Text: "附件", Attachments: []messages.AttachmentReference{{ID: file, Kind: "file"}}}, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	click := enqueueClick(t, f, claimClick, "回调")
	execClaim(t, f.store, "INSERT INTO interaction_attachments VALUES(?,?)", click.EventID, file)
	var cursor leaseGroup
	scan := func(at time.Time) {
		t.Helper()
		if err := cursor.scan(ctx, f.other, at); err != nil {
			t.Fatal(err)
		}
	}
	now := click.CreatedAt.Add(24 * time.Hour)
	scan(now)
	checkLease(t, f.store, "SELECT count(*)=2 FROM deliveries WHERE state='pending' AND attempt=0")
	var first []Claimed
	for i := 1; i <= 8; i++ {
		out, err := ownedClaim(ctx, f.store, f.identity, "reader", 2, now)
		if err != nil || len(out) != 2 {
			t.Fatal(i, err)
		}
		if i == 1 {
			first = out
		}
		for j, c := range out {
			if c.Attempt != int64(i) || c.EventID != first[j].EventID || c.DeliveryID != first[j].DeliveryID || string(c.Event) != string(first[j].Event) {
				t.Fatal("快照或序号变化", i)
			}
		}
		end := out[0].LeaseUntil
		scan(end.Add(-1))
		checkLease(t, f.store, "SELECT count(*)=2 FROM deliveries WHERE state='leased' AND attempt=?", i-1)
		scan(end)
		now = end.Add(24 * time.Hour)
		scan(now)
		state := "retry_wait"
		if i == 8 {
			state = "failed"
		}
		checkLease(t, f.store, `SELECT count(*)=2 FROM deliveries WHERE state=? AND attempt=? AND state_version=? AND
 lease_token_hash IS NULL AND lease_until IS NULL AND lease_credential_generation IS NULL AND
 (SELECT count(*) FROM changes WHERE type='delivery.upsert' AND entity_id=delivery_id)=state_version`, state, i, 2*i+1)
	}
	checkLease(t, f.other, `SELECT EXISTS(SELECT 1 FROM delivery_attachments) AND EXISTS(SELECT 1 FROM interaction_attachments)
 AND EXISTS(SELECT 1 FROM interaction_events) AND EXISTS(SELECT 1 FROM message_attachments)
 AND (SELECT count(*) FROM idempotency WHERE expired_at IS NULL)=2 AND (SELECT count(*) FROM messages)=2`)
}
