package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

func ownedAck(ctx context.Context, s *storage.Store, i bots.Identity, r LeaseRequest, now time.Time) (AckReceipt, error) {
	var out AckReceipt
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = AckTx(ctx, tx, i, r, now)
		return err
	})
	if err != nil {
		return AckReceipt{}, err
	}
	return out, nil
}

func checkLease(t *testing.T, s *storage.Store, q string, args ...any) {
	t.Helper()
	var ok bool
	err := s.Read(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(q, args...).Scan(&ok) })
	if err != nil || !ok {
		t.Fatal(q, err)
	}
}

func TestAckReleaseAndReplay(t *testing.T) {
	f := setupMixed(t)
	ctx, bot := t.Context(), f.bot.Bot.ID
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
	now := time.Now().UTC()
	out, err := ownedClaim(ctx, f.store, f.identity, "reader", 2, now)
	if err != nil || len(out) != 2 || out[1].EventID != click.EventID {
		t.Fatal(err)
	}
	download := func() error {
		return f.other.Write(ctx, func(tx *sql.Tx) error {
			_, err := attachments.New(f.other).BotDownloadTx(ctx, tx, f.identity, file)
			return err
		})
	}
	if err := download(); err != nil {
		t.Fatal(err)
	}
	req := func(c Claimed) LeaseRequest {
		return LeaseRequest{strings.ToUpper(c.DeliveryID), "reader", c.LeaseToken}
	}
	for _, trigger := range []string{
		"BEFORE DELETE ON delivery_attachments BEGIN SELECT RAISE(IGNORE); END",
		"BEFORE INSERT ON changes BEGIN SELECT RAISE(ABORT,'failed'); END",
		"AFTER INSERT ON changes BEGIN UPDATE bots SET enabled=0; END",
	} {
		execClaim(t, f.store, "CREATE TRIGGER fault "+trigger)
		if _, err := ownedAck(ctx, f.store, f.identity, req(out[0]), now); err == nil {
			t.Fatal("故障未阻止确认")
		}
		execClaim(t, f.store, "DROP TRIGGER fault")
		checkLease(t, f.other, `SELECT (SELECT count(*) FROM delivery_attachments)=1 AND count(*)=2 FROM deliveries WHERE state='leased' AND state_version=2`)
	}
	at := now.Add(time.Nanosecond)
	for i, c := range out {
		receipt, err := ownedAck(ctx, f.store, f.identity, req(c), at)
		if err != nil || receipt != (AckReceipt{c.DeliveryID, c.EventID, at}) {
			t.Fatal("确认失败", err)
		}
		hash := sha256.Sum256([]byte(c.LeaseToken))
		checkLease(t, f.other, `SELECT count(*)=1 FROM deliveries WHERE delivery_id=? AND event_id=? AND state='acked' AND state_version=3
 AND ack_token_hash=? AND lease_token_hash IS NULL AND attempt=0 AND payload_json=?
 AND (SELECT count(*) FROM changes WHERE entity_id=delivery_id AND type='delivery.upsert')=3`, c.DeliveryID, c.EventID, hash[:], string(c.Event))
		if i == 0 {
			if err := download(); !errors.Is(err, bots.ErrNotFound) {
				t.Fatal("普通投递已确认，回调不可授权下载", err)
			}
			checkLease(t, f.other, `SELECT NOT EXISTS(SELECT 1 FROM delivery_attachments) AND EXISTS(SELECT 1 FROM interaction_events)
 AND EXISTS(SELECT 1 FROM interaction_attachments)`)
		}
	}
	checkLease(t, f.other, `SELECT NOT EXISTS(SELECT 1 FROM interaction_events) AND NOT EXISTS(SELECT 1 FROM interaction_attachments)
 AND EXISTS(SELECT 1 FROM message_attachments) AND (SELECT count(*) FROM messages)=2 AND (SELECT count(*) FROM idempotency WHERE expired_at IS NULL)=2`)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(ctx, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	late := at.Add(time.Hour)
	for _, c := range out {
		receipt, err := ownedAck(ctx, s, f.identity, req(c), late)
		if err != nil || receipt != (AckReceipt{c.DeliveryID, c.EventID, at}) {
			t.Fatal("重启重放失败", err)
		}
		if _, err := ownedRenew(ctx, s, f.identity, req(c), 1, at); !errors.Is(err, ErrLeaseConflict) {
			t.Fatal(err)
		}
		for _, bad := range []LeaseRequest{{c.DeliveryID, "other", c.LeaseToken}, {c.DeliveryID, "reader", "other"}} {
			if _, err := ownedAck(ctx, s, f.identity, bad, late); !errors.Is(err, ErrLeaseConflict) {
				t.Fatal(err)
			}
		}
	}
	checkLease(t, s, `SELECT count(*)=2 FROM deliveries WHERE state_version=3 AND (SELECT count(*) FROM changes WHERE type='delivery.upsert')=6`)
	execClaim(t, s, "UPDATE bots SET enabled=0")
	if _, err := ownedAck(ctx, s, f.identity, req(out[0]), late); !errors.Is(err, bots.ErrForbidden) {
		t.Fatal(err)
	}
	execClaim(t, s, "UPDATE bots SET enabled=1")
	repo := bots.New(s)
	token, _, err := repo.RotateAPIToken(ctx, bot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ownedAck(ctx, s, f.identity, req(out[0]), late); !errors.Is(err, bots.ErrUnauthorized) {
		t.Fatal(err)
	}
	fresh, err := repo.Authenticate(ctx, bot, bots.APIToken, token.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ownedAck(ctx, s, fresh, req(out[0]), late); !errors.Is(err, ErrLeaseConflict) {
		t.Fatal(err)
	}
	execClaim(t, s, "DELETE FROM bots")
	if _, err := ownedAck(ctx, s, fresh, req(out[0]), late); !errors.Is(err, bots.ErrUnauthorized) {
		t.Fatal(err)
	}
	checkLease(t, s, "SELECT count(*)=2 FROM idempotency WHERE expired_at IS NOT NULL AND result_json IS NULL")
}

func TestAckConcurrentReplay(t *testing.T) {
	f := setupClaim(t)
	ctx := t.Context()
	now := enqueue(t, f.store, f.identity.BotID()).Message.CreatedAt
	out, err := ownedClaim(ctx, f.store, f.identity, "worker", 1, now)
	if err != nil || len(out) != 1 {
		t.Fatal(err)
	}
	req := LeaseRequest{out[0].DeliveryID, "worker", out[0].LeaseToken}
	start := make(chan struct{})
	results := make(chan AckReceipt, 2)
	for i, s := range []*storage.Store{f.store, f.other} {
		go func() {
			<-start
			receipt, err := ownedAck(ctx, s, f.identity, req, now.Add(time.Duration(i)))
			if err != nil {
				t.Error(err)
			}
			results <- receipt
		}()
	}
	close(start)
	if a, b := <-results, <-results; a != b || a.EventID != out[0].EventID {
		t.Fatal("并发回执不同")
	}
	checkLease(t, f.store, "SELECT state_version=3 AND state='acked' FROM deliveries")
}
