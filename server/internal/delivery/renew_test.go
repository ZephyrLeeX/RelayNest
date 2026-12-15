package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/changes"
	"relaynest/server/internal/storage"
)

func ownedRenew(ctx context.Context, s *storage.Store, i bots.Identity, r LeaseRequest, seconds int, now time.Time) (time.Time, error) {
	var out time.Time
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = RenewTx(ctx, tx, i, r, seconds, now)
		return err
	})
	if err != nil {
		return time.Time{}, err
	}
	return out, nil
}

func TestRenewLimitsAndScope(t *testing.T) {
	f := setupClaim(t)
	ctx := t.Context()
	now := enqueue(t, f.store, f.identity.BotID()).Message.CreatedAt
	out, err := ownedClaim(ctx, f.store, f.identity, "worker", 1, now)
	if err != nil || len(out) != 1 {
		t.Fatal(err)
	}
	c := out[0]
	req := LeaseRequest{c.DeliveryID, "worker", c.LeaseToken}
	other, _, err := f.bots.Create(ctx, bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	foreign := enqueue(t, f.store, other.Bot.ID)
	for _, tc := range []struct {
		r    LeaseRequest
		at   time.Time
		want error
	}{
		{LeaseRequest{foreign.Delivery.DeliveryID, "worker", c.LeaseToken}, now, bots.ErrNotFound},
		{LeaseRequest{c.DeliveryID, "Worker", c.LeaseToken}, now, ErrLeaseConflict},
		{LeaseRequest{c.DeliveryID, "worker", "old"}, now, ErrLeaseConflict},
		{req, now.Add(-1), ErrLeaseConflict},
		{req, c.LeaseUntil, ErrLeaseConflict},
	} {
		if _, err := ownedAck(ctx, f.store, f.identity, tc.r, tc.at); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
		if _, err := ownedRenew(ctx, f.other, f.identity, tc.r, 1, tc.at); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
	}
	for _, n := range []int{0, -1, 121} {
		if _, err := ownedRenew(ctx, f.store, f.identity, req, n, now); !errors.Is(err, ErrInvalidLease) {
			t.Fatal(err)
		}
	}
	execClaim(t, f.store, "CREATE TRIGGER fault BEFORE INSERT ON changes BEGIN SELECT RAISE(IGNORE); END")
	if _, err := ownedRenew(ctx, f.other, f.identity, req, 1, now); !errors.Is(err, ErrUnavailable) && !errors.Is(err, changes.ErrInvalidSequence) {
		t.Fatal(err)
	}
	execClaim(t, f.store, "DROP TRIGGER fault")
	end := c.LeaseUntil
	for _, n := range []int{1, 120, 120, 120, 120, 119, 1} {
		got, err := ownedRenew(ctx, f.other, f.identity, req, n, end.Add(-1))
		next := end.Add(time.Duration(n) * time.Second)
		if next.After(now.Add(10 * time.Minute)) {
			if !errors.Is(err, ErrLeaseLimitExceeded) || !got.IsZero() {
				t.Fatal("超限", err)
			}
			continue
		}
		if err != nil || !next.Equal(got) {
			t.Fatal(got, err)
		}
		end = got
	}
	hash := sha256.Sum256([]byte(c.LeaseToken))
	checkLease(t, f.store, `SELECT state='leased' AND attempt=0 AND retry_generation=0 AND state_version=7
 AND lease_started_at=? AND lease_until=? AND lease_token_hash=? AND event_id=?
 AND (SELECT count(*) FROM changes WHERE entity_id=delivery_id AND type='delivery.upsert')=7
 FROM deliveries WHERE delivery_id=?`, now.Format(fixedUTC), now.Add(10*time.Minute).Format(fixedUTC), hash[:], c.EventID, c.DeliveryID)
	if _, err := ownedAck(ctx, f.store, f.identity, req, end.Add(-1)); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query("EXPLAIN QUERY PLAN "+leaseQuery, c.DeliveryID, f.identity.BotID())
		if err != nil {
			return err
		}
		defer rows.Close()
		var a, b, d int
		var detail string
		if !rows.Next() || rows.Scan(&a, &b, &d, &detail) != nil || !strings.Contains(detail, "SEARCH deliveries") || !strings.Contains(detail, "delivery_id=?") {
			t.Fatal(detail)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRenewConcurrentExpiry(t *testing.T) {
	f := setupClaim(t)
	ctx := t.Context()
	now := enqueue(t, f.store, f.identity.BotID()).Message.CreatedAt
	out, err := ownedClaim(ctx, f.store, f.identity, "worker", 1, now)
	if err != nil || len(out) != 1 {
		t.Fatal(err)
	}
	c := out[0]
	req := LeaseRequest{c.DeliveryID, "worker", c.LeaseToken}
	// 续约先提交则过期扫描不会重领；扫描先提交则旧租约不能改写新领取。
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		<-start
		_, err := ownedRenew(ctx, f.other, f.identity, req, 120, c.LeaseUntil.Add(-1))
		done <- err
	}()
	close(start)
	at := c.LeaseUntil.Add(time.Minute)
	again, err := ownedClaim(ctx, f.store, f.identity, "worker", 1, at)
	renewErr := <-done
	if err != nil {
		t.Fatal(err)
	}
	if renewErr == nil {
		if len(again) != 0 {
			t.Fatal("续约后发生重领")
		}
		at = at.Add(2 * time.Minute)
		again, err = ownedClaim(ctx, f.store, f.identity, "worker", 1, at)
	} else if !errors.Is(renewErr, ErrLeaseConflict) {
		t.Fatal(renewErr)
	}
	if err != nil || len(again) != 1 || again[0].Attempt != 2 || again[0].LeaseToken == c.LeaseToken {
		t.Fatal(err)
	}
	if _, err := ownedRenew(ctx, f.other, f.identity, req, 1, at); !errors.Is(err, ErrLeaseConflict) {
		t.Fatal(err)
	}
	if _, err := ownedAck(ctx, f.other, f.identity, req, at); !errors.Is(err, ErrLeaseConflict) {
		t.Fatal(err)
	}
	req.LeaseToken = again[0].LeaseToken
	if _, err := ownedAck(ctx, f.store, f.identity, req, at); err != nil {
		t.Fatal(err)
	}
}
