package retention

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"relaynest/server/internal/changes"
	"relaynest/server/internal/storage"
	read "relaynest/server/internal/sync"
)

func openRetention(t *testing.T) (*storage.Store, *storage.Store) {
	t.Helper()
	cfg := storage.Config{Path: filepath.Join(t.TempDir(), "retention.sqlite")}
	open := func() *storage.Store {
		store, err := storage.Open(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		return store
	}
	return open(), open()
}

func appendRetentionEvents(t *testing.T, s *storage.Store, times ...time.Time) []changes.Sequence {
	t.Helper()
	ctx := context.Background()
	seqs := make([]changes.Sequence, 0, len(times))
	err := s.Write(ctx, func(tx *sql.Tx) error {
		for _, created := range times {
			seq, err := changes.Append(ctx, tx, changes.Metadata{
				Type: changes.BotUpsert, EntityID: "fixture-bot", Revision: 1, CreatedAt: created,
			})
			if err != nil {
				return err
			}
			seqs = append(seqs, seq)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return seqs
}

func retentionExec(t *testing.T, s *storage.Store, query string) {
	t.Helper()
	ctx := context.Background()
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func prune(t *testing.T, s *storage.Store, now time.Time, days int64) ChangeLogPruneResult {
	t.Helper()
	ctx := context.Background()
	var result ChangeLogPruneResult
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = PruneChangeLogTx(ctx, tx, now, days)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func retentionWindow(t *testing.T, s *storage.Store, pos *read.ChangePosition, limit int) (read.ChangeWindow, error) {
	t.Helper()
	ctx := context.Background()
	var window read.ChangeWindow
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		window, err = read.ReadChangeWindowTx(ctx, tx, "device", pos, limit)
		return err
	})
	return window, err
}

func retentionState(t *testing.T, s *storage.Store) (any, int) {
	t.Helper()
	var floor any
	var events int
	err := s.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT change_floor,(SELECT count(*) FROM changes) FROM system_state WHERE id=1").Scan(&floor, &events)
	})
	if err != nil {
		t.Fatal(err)
	}
	return floor, events
}

func TestPruneChangeLogOrderedPrefixAndSyncFloor(t *testing.T) {
	s, other := openRetention(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 9, 1, 30, 0, 456, time.FixedZone("offset", 8*60*60))
	cutoff := now.AddDate(0, 0, -30)
	first := appendRetentionEvents(t, s, cutoff.Add(-time.Nanosecond))[0]
	// SQLite AUTOINCREMENT 产生的实际序号可以有空洞。
	retentionExec(t, s, "UPDATE sqlite_sequence SET seq=10 WHERE name='changes'")
	later := appendRetentionEvents(t, s, cutoff, cutoff.Add(time.Nanosecond), cutoff.Add(-time.Hour), now.Add(time.Hour))
	atFloor, err := retentionWindow(t, s, nil, 2)
	if err != nil || atFloor.Next.Position != later[0] || atFloor.Next.CycleComplete {
		t.Fatalf("未取得原有边界游标: %+v %v", atFloor, err)
	}

	var stale read.ChangePosition
	if err := s.Read(ctx, func(tx *sql.Tx) error {
		before, err := read.ReadChangeWindowTx(ctx, tx, "device", nil, 1)
		if err != nil {
			return err
		}
		if before.Next.Position != first {
			t.Fatalf("初始游标不符: %+v", before)
		}
		stale = before.Next
		if result := prune(t, other, now, 30); result != (ChangeLogPruneResult{Floor: later[0], Deleted: 2}) {
			t.Fatalf("过期前缀应恰好删除两行: %+v", result)
		}
		fixed, err := read.ReadChangeWindowTx(ctx, tx, "device", &before.Next, 1)
		if err != nil || len(fixed.Events) != 1 || fixed.Events[0].Sequence != later[0] {
			t.Fatalf("旧读事务未保留自己的快照: %+v %v", fixed, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, position := range []*read.ChangePosition{nil, &stale} {
		out, err := retentionWindow(t, other, position, 10)
		if !errors.Is(err, read.ErrChangeWindowReset) || !reflect.DeepEqual(out, read.ChangeWindow{}) {
			t.Fatalf("低于 floor 未显式重建: %+v %v", out, err)
		}
	}
	resume, err := retentionWindow(t, other, &atFloor.Next, 10)
	if err != nil || len(resume.Events) != 3 || !resume.Next.CycleComplete ||
		resume.Events[0].Sequence != later[1] || resume.Events[1].Sequence != later[2] || resume.Events[2].Sequence != later[3] {
		t.Fatalf("等于 floor 未保留当前含逆序时间的尾部: %+v %v", resume, err)
	}
	if again := prune(t, s, now.Add(-time.Hour), 30); again != (ChangeLogPruneResult{Floor: later[0]}) {
		t.Fatalf("回拨时钟不应推进或回退已经提交的 floor: %+v", again)
	}
	if result := prune(t, s, now.Add(time.Nanosecond), 30); result != (ChangeLogPruneResult{Floor: later[2], Deleted: 2}) {
		t.Fatalf("首条刚到期后应继续删除其后的旧事件: %+v", result)
	}
	if result := prune(t, s, now.AddDate(0, 0, 30).Add(time.Hour), 30); result != (ChangeLogPruneResult{Floor: later[3], Deleted: 1}) {
		t.Fatalf("最后事件精确到期应可清理: %+v", result)
	}
	empty, err := retentionWindow(t, other, &resume.Next, 10)
	if err != nil || len(empty.Events) != 0 || empty.Next != resume.Next {
		t.Fatalf("全删后逻辑水位回退: %+v %v", empty, err)
	}
	newSeq := appendRetentionEvents(t, s, now.AddDate(0, 0, 31))[0]
	if newSeq <= later[3] {
		t.Fatalf("新追加的水位未超过清理前缀: %d", newSeq)
	}
	window, err := retentionWindow(t, other, &empty.Next, 10)
	if err != nil || len(window.Events) != 1 || window.Events[0].Sequence != newSeq ||
		window.Next.Epoch != empty.Next.Epoch || window.Next.Position != newSeq {
		t.Fatalf("原 epoch 无法追赶新事件: %+v %v", window, err)
	}
}

func TestPruneChangeLogBatchAndTwoStores(t *testing.T) {
	first, second := openRetention(t)
	ctx := context.Background()
	now := time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)
	times := make([]time.Time, 2*changeLogBatchSize+1)
	for i := range times {
		times[i] = now.AddDate(0, 0, -30)
	}
	seqs := appendRetentionEvents(t, first, times...)
	type outcome struct {
		result ChangeLogPruneResult
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, store := range []*storage.Store{first, second} {
		go func() {
			<-start
			var out outcome
			out.err = store.Write(ctx, func(tx *sql.Tx) error {
				var err error
				out.result, err = PruneChangeLogTx(ctx, tx, now, 30)
				return err
			})
			results <- out
		}()
	}
	close(start)
	floors := make([]changes.Sequence, 0, 2)
	for range 2 {
		out := <-results
		if out.err != nil || out.result.Deleted != changeLogBatchSize {
			t.Fatalf("双 Store 单批有界失败: %+v %v", out.result, out.err)
		}
		floors = append(floors, out.result.Floor)
	}
	slices.Sort(floors)
	if !slices.Equal(floors, []changes.Sequence{seqs[changeLogBatchSize-1], seqs[2*changeLogBatchSize-1]}) {
		t.Fatalf("双 Store 重复消费或跳过事件: %v", floors)
	}
	last := seqs[len(seqs)-1]
	if result := prune(t, second, now, 30); result != (ChangeLogPruneResult{Floor: last, Deleted: 1}) {
		t.Fatalf("未逐批处理最后一行: %+v", result)
	}
	if result := prune(t, first, now, 30); result != (ChangeLogPruneResult{Floor: last}) {
		t.Fatalf("重复运行改变已空日志的 floor: %+v", result)
	}
}

func TestPruneChangeLogFailureRollsBack(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		setup  string
		staged bool
	}{
		{"delete-abort", `CREATE TRIGGER fail BEFORE DELETE ON changes BEGIN SELECT RAISE(ABORT,'test'); END`, false},
		{"delete-ignore", `CREATE TRIGGER fail BEFORE DELETE ON changes BEGIN SELECT RAISE(IGNORE); END`, false},
		{"floor-ignore", `CREATE TRIGGER fail BEFORE UPDATE OF change_floor ON system_state BEGIN SELECT RAISE(IGNORE); END`, false},
		{"floor-rewrite", `CREATE TRIGGER fail AFTER UPDATE OF change_floor ON system_state BEGIN UPDATE system_state SET change_floor=OLD.change_floor WHERE id=1; END`, false},
		{"commit", `CREATE TABLE parent(id PRIMARY KEY);
			CREATE TABLE child(id REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);`, true},
		{"cancel", "", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, other := openRetention(t)
			now := time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)
			last := appendRetentionEvents(t, s, now.AddDate(0, 0, -30))[0]
			if scenario.setup != "" {
				retentionExec(t, s, scenario.setup)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var candidate ChangeLogPruneResult
			var staged bool
			err := s.Write(ctx, func(tx *sql.Tx) error {
				var err error
				candidate, err = PruneChangeLogTx(ctx, tx, now, 30)
				if err != nil {
					return err
				}
				staged = candidate == (ChangeLogPruneResult{Floor: last, Deleted: 1})
				if scenario.name == "commit" {
					// 在清理成功返回候选后注入延迟约束，必须在 SQLite COMMIT 才失败。
					if _, err := tx.ExecContext(ctx, "INSERT INTO child VALUES(1)"); err != nil {
						t.Fatalf("延迟外键写入在 COMMIT 前失败: %v", err)
					}
				}
				if scenario.name == "cancel" {
					cancel()
					return ctx.Err()
				}
				return nil
			})
			floor, count := retentionState(t, other)
			if err == nil || staged != scenario.staged || floor != int64(0) || count != 1 {
				t.Fatalf("事务失败未保持前缀及 floor: %+v %v %v %v %d", candidate, err, staged, floor, count)
			}
			if scenario.name == "cancel" && !errors.Is(err, context.Canceled) ||
				!scenario.staged && (!errors.Is(err, ErrChangeLogUnavailable) || candidate != (ChangeLogPruneResult{})) {
				t.Fatalf("错误分类或失败候选不一致: %+v %v", candidate, err)
			}
			if scenario.name == "commit" {
				var foreignKeyError interface{ Code() int }
				if !errors.As(err, &foreignKeyError) || foreignKeyError.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
					t.Fatalf("预期 SQLite COMMIT 返回延迟外键错误: %v", err)
				}
				var children int
				err := other.Read(ctx, func(tx *sql.Tx) error {
					return tx.QueryRowContext(ctx, "SELECT count(*) FROM child").Scan(&children)
				})
				if err != nil || children != 0 {
					t.Fatalf("COMMIT 失败后残留延迟写入: %d %v", children, err)
				}
			} else if scenario.setup != "" {
				retentionExec(t, other, "DROP TRIGGER fail")
			}
			if retry := prune(t, other, now, 30); retry != (ChangeLogPruneResult{Floor: last, Deleted: 1}) {
				t.Fatalf("回滚后另一 Store 无法重试: %+v", retry)
			}
		})
	}
}

func TestPruneChangeLogRejectsCorruptState(t *testing.T) {
	for _, fixture := range []struct {
		name, query string
	}{
		{"blob-epoch", "UPDATE system_state SET sync_epoch=CAST(sync_epoch AS BLOB) WHERE id=1"},
		{"invalid-epoch", "UPDATE system_state SET sync_epoch='00000000-0000-0000-0000-000000000000' WHERE id=1"},
		{"blob-floor", "UPDATE system_state SET change_floor=x'30' WHERE id=1"},
		{"persisted-below-floor", "UPDATE system_state SET change_floor=1 WHERE id=1"},
		{"blob-time", "UPDATE changes SET created_at=CAST(created_at AS BLOB) WHERE change_seq=2"},
		{"time-offset", "UPDATE changes SET created_at='2026-01-01T00:00:00+00:00' WHERE change_seq=2"},
		{"time-invalid", "UPDATE changes SET created_at='2026-13-99T00:00:00Z' WHERE change_seq=2"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			s, other := openRetention(t)
			ctx := context.Background()
			now := time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)
			appendRetentionEvents(t, s, now.AddDate(0, 0, -30), now.AddDate(0, 0, -30))
			retentionExec(t, s, fixture.query)
			oldFloor, oldCount := retentionState(t, other)
			err := s.Write(ctx, func(tx *sql.Tx) error {
				result, err := PruneChangeLogTx(ctx, tx, now, 30)
				if result != (ChangeLogPruneResult{}) {
					t.Fatalf("损坏元数据产生了事务候选: %+v", result)
				}
				return err
			})
			floor, count := retentionState(t, other)
			if !errors.Is(err, ErrChangeLogUnavailable) || !reflect.DeepEqual(floor, oldFloor) || count != oldCount {
				t.Fatalf("损坏元数据被部分清理: %v %v %d", err, floor, count)
			}
		})
	}
}

func TestPruneChangeLogAgeInputAndHugeRetention(t *testing.T) {
	s, _ := openRetention(t)
	ctx := context.Background()
	now := time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)
	appendRetentionEvents(t, s, time.Date(1, 1, 2, 0, 0, 0, 0, time.UTC))
	if result := prune(t, s, now, math.MaxInt64); result != (ChangeLogPruneResult{}) {
		t.Fatalf("巨大合法保留天数溢出: %+v", result)
	}
	if _, err := PruneChangeLogTx(ctx, nil, now, 30); !errors.Is(err, changes.ErrInvalidTransaction) {
		t.Fatalf("缺事务未拒绝: %v", err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		for _, fixture := range []struct {
			now  time.Time
			days int64
		}{{now, 0}, {now, -1}, {time.Time{}, 30}, {now.AddDate(1, 0, 0), 30}} {
			if result, err := PruneChangeLogTx(ctx, tx, fixture.now, fixture.days); !errors.Is(err, ErrInvalidRetention) ||
				result != (ChangeLogPruneResult{}) {
				return errors.New("无效时钟或天数未拒绝")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPruneChangeLogRejectsExtraTailDelete(t *testing.T) {
	for _, scenario := range []struct {
		name, trigger string
	}{
		{"delete", `CREATE TRIGGER fail AFTER DELETE ON changes WHEN OLD.change_seq=1
			BEGIN DELETE FROM changes WHERE change_seq=2; END`},
		{"floor", `CREATE TRIGGER fail AFTER UPDATE OF change_floor ON system_state
			BEGIN DELETE FROM changes WHERE change_seq=2; END`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, other := openRetention(t)
			ctx := context.Background()
			now := time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)
			seqs := appendRetentionEvents(t, s, now.AddDate(0, 0, -31), now, now.Add(time.Hour))
			if !slices.Equal(seqs, []changes.Sequence{1, 2, 3}) {
				t.Fatalf("触发器夹具未命中预期序号: %v", seqs)
			}
			first, err := retentionWindow(t, other, nil, 1)
			if err != nil || first.Next.Position != seqs[0] || first.Next.HighWatermark != seqs[2] || first.Next.CycleComplete {
				t.Fatalf("未获得原游标: %+v %v", first, err)
			}
			retentionExec(t, s, scenario.trigger)
			var candidate ChangeLogPruneResult
			failed := s.Write(ctx, func(tx *sql.Tx) error {
				var err error
				candidate, err = PruneChangeLogTx(ctx, tx, now, 30)
				return err
			})
			assertTail := func() {
				t.Helper()
				page, err := retentionWindow(t, other, &first.Next, 10)
				if err != nil || len(page.Events) != 2 || page.Events[0].Sequence != seqs[1] ||
					page.Events[1].Sequence != seqs[2] || page.Next.Position != first.Next.HighWatermark ||
					page.Next.Epoch != first.Next.Epoch || !page.Next.CycleComplete {
					t.Fatalf("原有效游标的下一页丢失了未到期事件: %+v %v", page, err)
				}
			}
			assertTail()
			floor, count := retentionState(t, other)
			if !errors.Is(failed, ErrChangeLogUnavailable) || candidate != (ChangeLogPruneResult{}) ||
				floor != int64(0) || count != 3 {
				t.Fatalf("附加删除未阻止提交或未完整回滚: %+v %v floor=%v count=%d", candidate, failed, floor, count)
			}
			retentionExec(t, other, "DROP TRIGGER fail")
			if retry := prune(t, other, now, 30); retry != (ChangeLogPruneResult{Floor: seqs[0], Deleted: 1}) {
				t.Fatalf("移除故障后不能清理原前缀: %+v", retry)
			}
			assertTail()
		})
	}
}
