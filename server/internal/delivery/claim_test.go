package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

type fixture struct {
	cfg          storage.Config
	store, other *storage.Store
	bots         *bots.Repository
	bot          bots.Created
	identity     bots.Identity
}

func setupClaim(t *testing.T) fixture {
	t.Helper()
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "claims.sqlite")}
	open := func() *storage.Store {
		s, err := storage.Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s, other := open(), open()
	repo := bots.New(s)
	b, _, err := repo.Create(t.Context(), bots.CreateRequest{Name: "claim-test", Enabled: true,
		Capabilities: bots.Capabilities{Send: true, Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	i, err := repo.Authenticate(t.Context(), b.Bot.ID, bots.APIToken, b.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{cfg, s, other, repo, b, i}
}

func enqueue(t *testing.T, s *storage.Store, botID string) messages.Created {
	t.Helper()
	var out messages.Created
	err := s.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		out, err = messages.New(s).CreateAdministratorTx(t.Context(), tx, messages.TextInput{BotID: botID, Format: "plain", Text: "管理员消息"})
		return err
	})
	if err != nil || out.Delivery == nil {
		t.Fatalf("管理员入队: %v", err)
	}
	return out
}

func execClaim(t *testing.T, s *storage.Store, stmt string, args ...any) {
	t.Helper()
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), stmt, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func ownedClaim(ctx context.Context, s *storage.Store, i bots.Identity, consumer string, limit int, now time.Time) ([]Claimed, error) {
	var out []Claimed
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = ClaimPendingTx(ctx, tx, i, consumer, limit, now)
		return err
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func TestClaimPendingDueOrderAndSnapshot(t *testing.T) {
	f := setupClaim(t)
	future, first, second, later := enqueue(t, f.store, f.bot.Bot.ID), enqueue(t, f.store, f.bot.Bot.ID), enqueue(t, f.store, f.bot.Bot.ID), enqueue(t, f.store, f.bot.Bot.ID)
	now := time.Date(2026, 12, 12, 11, 42, 5, 100, time.UTC)
	for i, event := range []messages.Created{future, first, second, later} {
		delta := []time.Duration{time.Second, -100, 0, 1}[i]
		execClaim(t, f.store, "UPDATE deliveries SET next_attempt_at=? WHERE delivery_id=?", now.Add(delta).Format(time.RFC3339Nano), event.Delivery.DeliveryID)
	}
	execClaim(t, f.store, "UPDATE deliveries SET attempt=7,retry_generation=2 WHERE delivery_id=?", first.Delivery.DeliveryID)
	execClaim(t, f.store, "UPDATE messages SET text='later' WHERE id=?", first.Message.ID)
	foreign, _, err := f.bots.Create(t.Context(), bots.CreateRequest{Name: "foreign", Enabled: true, Capabilities: bots.Capabilities{Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	other := enqueue(t, f.store, foreign.Bot.ID)
	execClaim(t, f.store, "UPDATE deliveries SET next_attempt_at=? WHERE delivery_id=?", now.Add(-time.Hour).Format(time.RFC3339Nano), other.Delivery.DeliveryID)
	got, err := ownedClaim(t.Context(), f.store, f.identity, "消费者", 2, now)
	if err != nil || len(got) != 2 {
		t.Fatalf("领取: %d %v", len(got), err)
	}
	for i, ev := range []messages.Created{first, second} {
		l := got[i]
		if l.DeliveryID != ev.Delivery.DeliveryID || l.EventID != ev.Delivery.EventID || !slices.Equal(l.Event, ev.Delivery.PayloadJSON) ||
			l.LeaseToken == "" || !l.LeaseUntil.Equal(now.Add(120*time.Second)) {
			t.Fatal("不可变快照、领取顺序或期限不匹配")
		}
	}
	if got[0].LeaseToken == got[1].LeaseToken || got[0].Attempt != 8 || got[0].RetryGeneration != 2 || got[1].Attempt != 1 || got[1].RetryGeneration != 0 {
		t.Fatal("令牌或已消耗次数与领取序号不匹配")
	}
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.Open(t.Context(), f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Read(t.Context(), func(tx *sql.Tx) error {
		for _, l := range got {
			var state, consumer, start, until string
			var version, attempt, generation, n int64
			var hash []byte
			if err := tx.QueryRow(`SELECT state,lease_consumer_id,lease_started_at,lease_until,state_version,attempt,
				lease_credential_generation,lease_token_hash FROM deliveries WHERE delivery_id=?`, l.DeliveryID).
				Scan(&state, &consumer, &start, &until, &version, &attempt, &generation, &hash); err != nil {
				return err
			}
			digest := sha256.Sum256([]byte(l.LeaseToken))
			if state != "leased" || consumer != "消费者" || start != now.Format(fixedUTC) || until != l.LeaseUntil.Format(fixedUTC) ||
				version != 2 || attempt != l.Attempt-1 || generation != f.identity.Generation() || !slices.Equal(hash, digest[:]) {
				t.Fatal("重开后租约字段错误")
			}
			if err := tx.QueryRow("SELECT count(*) FROM changes WHERE type='delivery.upsert' AND entity_id=? AND revision=2 AND bot_id=?",
				l.DeliveryID, f.bot.Bot.ID).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatal("状态变化与领取未一起持久化")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if out, err := ownedClaim(t.Context(), reopened, f.identity, "after", 100, now); err != nil || len(out) != 0 {
		t.Fatalf("未来、外域或活动租约被领取: %d %v", len(out), err)
	}
	out, err := ownedClaim(t.Context(), reopened, f.identity, "after", 1, now.Add(1))
	if err != nil || len(out) != 1 || out[0].DeliveryID != later.Delivery.DeliveryID {
		t.Fatalf("同秒纳秒边界: %d %v", len(out), err)
	}
}

func TestClaimPendingAuthorizationAndRace(t *testing.T) {
	f := setupClaim(t)
	event := enqueue(t, f.store, f.bot.Bot.ID)
	now := event.Message.CreatedAt.Add(time.Second)
	webhook, err := f.bots.Authenticate(t.Context(), f.bot.Bot.ID, bots.WebhookKey, f.bot.WebhookKey.Key)
	if err != nil {
		t.Fatal(err)
	}
	sendOnly, _, err := f.bots.Create(t.Context(), bots.CreateRequest{Name: "send-only", Enabled: true, Capabilities: bots.Capabilities{Send: true}})
	if err != nil {
		t.Fatal(err)
	}
	sender, err := f.bots.Authenticate(t.Context(), sendOnly.Bot.ID, bots.APIToken, sendOnly.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []bots.Identity{webhook, sender, {}} {
		if out, err := ownedClaim(t.Context(), f.store, i, "consumer", 1, now); out != nil || !errors.Is(err, bots.ErrForbidden) {
			t.Fatalf("权限: %v", err)
		}
	}
	type result struct {
		out []Claimed
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for n, s := range []*storage.Store{f.store, f.other} {
		wg.Go(func() {
			<-start
			got, err := ownedClaim(t.Context(), s, f.identity, string(rune('a'+n)), 1, now)
			results <- result{got, err}
		})
	}
	close(start)
	wg.Wait()
	close(results)
	var won []Claimed
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		won = append(won, r.out...)
	}
	if len(won) != 1 || won[0].DeliveryID != event.Delivery.DeliveryID {
		t.Fatalf("双 Store 竞争结果: %d", len(won))
	}
	execClaim(t, f.store, "UPDATE bot_credentials SET generation=generation+1 WHERE bot_id=? AND kind='api_token'", f.bot.Bot.ID)
	if out, err := ownedClaim(t.Context(), f.other, f.identity, "consumer", 1, now); out != nil || !errors.Is(err, bots.ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestClaimPendingBatchRollback(t *testing.T) {
	for _, mode := range []string{"update", "change-ignore", "extra-write", "credential", "commit", "cancel", "version"} {
		t.Run(mode, func(t *testing.T) {
			f := setupClaim(t)
			_ = enqueue(t, f.store, f.bot.Bot.ID)
			second := enqueue(t, f.store, f.bot.Bot.ID)
			now := second.Message.CreatedAt.Add(time.Second)
			switch mode {
			case "update":
				execClaim(t, f.store, `CREATE TRIGGER fault BEFORE UPDATE OF state ON deliveries
					WHEN NEW.enqueue_seq>(SELECT min(enqueue_seq) FROM deliveries) BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			case "change-ignore":
				execClaim(t, f.store, `CREATE TRIGGER fault BEFORE INSERT ON changes
					WHEN NEW.type='delivery.upsert' AND NEW.revision=2 BEGIN SELECT RAISE(IGNORE); END`)
			case "extra-write":
				execClaim(t, f.store, `CREATE TRIGGER fault AFTER UPDATE OF state ON deliveries
					BEGIN UPDATE deliveries SET next_attempt_at='unintended' WHERE delivery_id=NEW.delivery_id; END`)
			case "credential":
				execClaim(t, f.store, `CREATE TRIGGER fault AFTER UPDATE OF state ON deliveries
					BEGIN UPDATE bot_credentials SET generation=generation+1 WHERE bot_id=NEW.bot_id AND kind='api_token'; END`)
			case "commit":
				execClaim(t, f.store, `CREATE TABLE parent(id PRIMARY KEY); CREATE TABLE child(id REFERENCES parent DEFERRABLE INITIALLY DEFERRED)`)
			case "version":
				execClaim(t, f.store, "UPDATE deliveries SET state_version=9223372036854775807 WHERE delivery_id=?", second.Delivery.DeliveryID)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var staged []Claimed
			err := f.store.Write(ctx, func(tx *sql.Tx) error {
				var err error
				staged, err = ClaimPendingTx(ctx, tx, f.identity, "consumer", 2, now)
				if err != nil {
					return err
				}
				if mode == "commit" {
					_, err = tx.ExecContext(ctx, "INSERT INTO child VALUES(1)")
					if err != nil {
						t.Fatalf("延迟外键 INSERT 意外提前失败: %v", err)
					}
				}
				if mode == "cancel" {
					cancel()
				}
				return err
			})
			if err == nil {
				t.Fatal("故障后事务提交成功")
			}
			switch mode {
			case "commit":
				var fk interface{ Code() int }
				if len(staged) != 2 || !errors.As(err, &fk) || fk.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
					t.Fatalf("没有命中真实 COMMIT 错误: %v", err)
				}
			case "cancel":
				if len(staged) != 2 {
					t.Fatalf("未在候选产生后取消: %v", err)
				}
			default:
				if staged != nil {
					t.Fatal("错误路径返回了候选")
				}
			}
			if err := f.other.Read(t.Context(), func(tx *sql.Tx) error {
				var rows, changes int
				if err := tx.QueryRow("SELECT count(*) FROM deliveries WHERE state='pending' AND lease_token_hash IS NULL AND next_attempt_at <> 'unintended'").Scan(&rows); err != nil {
					return err
				}
				if err := tx.QueryRow("SELECT count(*) FROM changes WHERE type='delivery.upsert' AND revision=2").Scan(&changes); err != nil {
					return err
				}
				if rows != 2 || changes != 0 {
					t.Fatalf("批次半提交: %d/%d", rows, changes)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
