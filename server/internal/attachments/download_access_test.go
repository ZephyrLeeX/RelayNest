package attachments

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/bots"
)

func TestDownloadAccessPlans(t *testing.T) {
	x := setup(t)
	for _, tc := range []struct {
		query, index string
		args         []any
	}{
		{sentDownload, "message_attachments_attachment", []any{"id", "file", "bot"}},
		{leasedDownload, "delivery_attachments_attachment", []any{"id", "bot", 1, "now", "now"}},
	} {
		if err := x.s.Read(t.Context(), func(tx *sql.Tx) error {
			rows, err := tx.Query("EXPLAIN QUERY PLAN "+tc.query, tc.args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			var plan string
			for rows.Next() {
				var n, p, v int
				var detail string
				if err := rows.Scan(&n, &p, &v, &detail); err != nil {
					return err
				}
				plan += detail + "\n"
			}
			t.Log(plan)
			if !strings.Contains(plan, tc.index+" (attachment_id=?)") || strings.Contains(plan, "SCAN ") || strings.Count(plan, "SEARCH ") != 2 {
				t.Errorf("下载应按附件反查后点查消息或事件")
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDownloadAccessLeaseBoundary(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	b := bots.New(x.s)
	created, _, err := b.Create(ctx, bots.CreateRequest{Name: "receive", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := b.Authenticate(ctx, created.Bot.ID, bots.APIToken, created.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	in := input()
	in.BotID = identity.BotID()
	in.Identity = "administrator"
	a, err := x.u.Upload(ctx, in, strings.NewReader("test"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	end := start.Add(2 * time.Minute)
	if err := x.s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO deliveries(delivery_id,event_id,bot_id,payload_json,enqueue_seq,next_attempt_at,state,lease_consumer_id,lease_token_hash,lease_started_at,lease_until,lease_credential_generation)
 VALUES('d','e',?,json_object('type','message.created','message',json_object('bot_id',?,'sender','administrator','attachments',json_array(json_object('id',?,'kind','file')))),1,?,'leased','c',zeroblob(32),?,?,?)`, in.BotID, in.BotID, a.ID, start.Format(leaseUTC), start.Format(leaseUTC), end.Format(leaseUTC), identity.Generation())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	check := func(now time.Time, want error) {
		t.Helper()
		x.r.now = func() time.Time { return now }
		err := x.s.Write(ctx, func(tx *sql.Tx) error {
			got, e := x.r.BotDownloadTx(ctx, tx, identity, a.ID)
			if (e == nil && got.ID != a.ID) || (e != nil && got.StorageKey != "") {
				t.Error("授权候选错误")
			}
			return e
		})
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v, want %v", now, err, want)
		}
	}
	check(start.Add(-time.Nanosecond), bots.ErrNotFound)
	check(start, nil)
	check(end.Add(-time.Nanosecond), nil)
	check(end, bots.ErrNotFound)
	if err := x.s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE deliveries SET lease_until='z'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	check(start, bots.ErrAPIIdentityUnavailable)
}
