package sync_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"relaynest/server/internal/changes"
	"relaynest/server/internal/storage"
	read "relaynest/server/internal/sync"
)

func readWindow(t *testing.T, store *storage.Store, device string, position *read.ChangePosition, limit int) read.ChangeWindow {
	t.Helper()
	window, err := queryWindow(ctx, store, device, position, limit)
	if err != nil {
		t.Fatal(err)
	}
	return window
}

func queryWindow(ctx context.Context, store *storage.Store, device string, position *read.ChangePosition, limit int) (read.ChangeWindow, error) {
	var window read.ChangeWindow
	err := store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		window, err = read.ReadChangeWindowTx(ctx, tx, device, position, limit)
		return err
	})
	return window, err
}

func appendWindowEvent(t *testing.T, store *storage.Store, kind changes.Type, entity string) changes.Sequence {
	t.Helper()
	var seq changes.Sequence
	err := store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		seq, err = changes.Append(ctx, tx, changes.Metadata{
			Type: kind, EntityID: entity, Revision: 1, CreatedAt: time.Now(),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func windowKinds(window read.ChangeWindow) []changes.Type {
	kinds := make([]changes.Type, 0, len(window.Events))
	for _, event := range window.Events {
		kinds = append(kinds, event.Metadata.Type)
	}
	return kinds
}

func TestChangeWindowFixedCycleAndDeviceScope(t *testing.T) {
	f := setup(t)
	seed(t, f, 1)
	hiddenBeforeRead := appendWindowEvent(t, f.s, changes.DeviceNotificationsUpdated, "other-device")
	_, readSeq, err := advance(ctx, f.s, f.bot.Bot.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	own := appendWindowEvent(t, f.other, changes.DeviceNotificationsUpdated, "current-device")
	oldHigh := appendWindowEvent(t, f.other, changes.DeviceNotificationsUpdated, "other-device")

	first := readWindow(t, f.s, "current-device", nil, 2)
	if !slices.Equal(windowKinds(first), []changes.Type{changes.BotUpsert, changes.MessageUpsert}) ||
		first.Next.CycleComplete || first.Next.HighWatermark != oldHigh ||
		first.Next.Position != first.Events[1].Sequence || first.Next.Position >= hiddenBeforeRead {
		t.Fatalf("unexpected first page: %+v", first)
	}
	seed(t, f, 1)
	postHigh := changes.Sequence(scalar(t, f.other, "SELECT max(change_seq) FROM changes"))
	second := readWindow(t, f.other, "current-device", &first.Next, 2)
	if !slices.Equal(windowKinds(second), []changes.Type{changes.ReadUpdated, changes.DeviceNotificationsUpdated}) ||
		second.Events[0].Sequence != readSeq || second.Events[1].Sequence != own ||
		second.Events[1].Metadata.EntityID != "current-device" || second.Events[1].Metadata.BotID != nil ||
		!second.Next.CycleComplete || second.Next.HighWatermark != oldHigh || second.Next.Position != oldHigh ||
		second.Next.Epoch != first.Next.Epoch {
		t.Fatalf("unexpected continuation: %+v", second)
	}
	third := readWindow(t, f.s, "current-device", &second.Next, 1)
	if !slices.Equal(windowKinds(third), []changes.Type{changes.MessageUpsert}) ||
		third.Events[0].Sequence != postHigh || !third.Next.CycleComplete ||
		third.Next.HighWatermark != postHigh || third.Next.Position != postHigh {
		t.Fatalf("unexpected new cycle: %+v", third)
	}
	hiddenOnly := appendWindowEvent(t, f.other, changes.DeviceNotificationsUpdated, "other-device")
	empty := readWindow(t, f.s, "current-device", &third.Next, 1)
	if len(empty.Events) != 0 || !empty.Next.CycleComplete || empty.Next.Position != hiddenOnly ||
		empty.Next.HighWatermark != hiddenOnly || empty.Next.Epoch != first.Next.Epoch {
		t.Fatalf("unexpected filtered empty cycle: %+v", empty)
	}
}

func TestChangeWindowSharesEntityReadSnapshot(t *testing.T) {
	f := setup(t)
	seed(t, f, 1)
	var previous read.ChangePosition
	err := f.s.Read(ctx, func(tx *sql.Tx) error {
		window, err := read.ReadChangeWindowTx(ctx, tx, "current-device", nil, 200)
		if err != nil {
			return err
		}
		if !slices.Equal(windowKinds(window), []changes.Type{changes.BotUpsert, changes.MessageUpsert}) {
			t.Fatalf("initial events: %+v", window)
		}
		previous = window.Next
		// 第二个 Store 可以在读取快照期间提交已读，新事件和新投影都不能穿透旧快照。
		if _, _, err := advance(ctx, f.other, f.bot.Bot.ID, 1); err != nil {
			return err
		}
		state, err := read.GetReadStateTx(ctx, tx, f.bot.Bot.ID)
		if err != nil {
			return err
		}
		again, err := read.ReadChangeWindowTx(ctx, tx, "current-device", nil, 200)
		if err != nil {
			return err
		}
		if again.Next != previous || state.ReadSeq != 0 || state.UnreadCount != 1 {
			t.Fatalf("a concurrent commit penetrated the read snapshot: %+v %+v", again, state)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	current := readWindow(t, f.other, "current-device", &previous, 200)
	if !slices.Equal(windowKinds(current), []changes.Type{changes.ReadUpdated}) ||
		get(t, f.other, f.bot.Bot.ID).ReadSeq != 1 {
		t.Fatalf("fresh transaction did not observe the commit: %+v", current)
	}
}

func TestChangeWindowRetentionAndEpoch(t *testing.T) {
	f := setup(t)
	seed(t, f, 3)
	first := readWindow(t, f.s, "device", nil, 1)
	floor := first.Next.Position + 1
	// 只构造已清理前缀的数据库边界，正式保留任务不在本测试接线。
	execSQL(t, f.other, "DELETE FROM changes WHERE change_seq <= ?; UPDATE system_state SET change_floor=? WHERE id=1", floor, floor)
	for _, position := range []*read.ChangePosition{nil, &first.Next} {
		window, err := queryWindow(ctx, f.s, "device", position, 2)
		if !errors.Is(err, read.ErrChangeWindowReset) || window.Events != nil || window.Next != (read.ChangePosition{}) {
			t.Fatalf("expired position was not reset: %+v %v", window, err)
		}
	}
	atFloor := first.Next
	atFloor.Position = floor
	resumed := readWindow(t, f.s, "device", &atFloor, 2)
	if len(resumed.Events) != 2 || resumed.Events[0].Sequence <= floor || !resumed.Next.CycleComplete {
		t.Fatalf("position at floor did not resume: %+v", resumed)
	}

	execSQL(t, f.other, "DELETE FROM changes; UPDATE system_state SET change_floor=? WHERE id=1", resumed.Next.Position)
	empty := readWindow(t, f.s, "device", &resumed.Next, 2)
	if len(empty.Events) != 0 || empty.Next != resumed.Next {
		t.Fatalf("cleared log regressed its watermark: %+v", empty)
	}
	eachEpoch := resumed.Next
	eachEpoch.Epoch = "11111111-1111-4111-8111-111111111111"
	window, err := queryWindow(ctx, f.other, "device", &eachEpoch, 2)
	if !errors.Is(err, read.ErrChangeWindowReset) || window.Events != nil || window.Next != (read.ChangePosition{}) {
		t.Fatalf("foreign epoch was not reset: %+v %v", window, err)
	}
}

func TestChangeWindowLimitsAndLargeSequence(t *testing.T) {
	store, err := storage.Open(ctx, storage.Config{Path: filepath.Join(t.TempDir(), "window.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	empty := readWindow(t, store, "device", nil, 200)
	if len(empty.Events) != 0 || empty.Next.Position != 0 || empty.Next.HighWatermark != 0 ||
		!empty.Next.CycleComplete || empty.Next.Epoch == "" {
		t.Fatalf("empty database: %+v", empty)
	}
	err = store.Write(ctx, func(tx *sql.Tx) error {
		for range 200 {
			if _, err := changes.Append(ctx, tx, changes.Metadata{Type: changes.SettingsUpdated,
				EntityID: "global", Revision: 1, CreatedAt: time.Now()}); err != nil {
				return err
			}
		}
		_, err := tx.Exec("UPDATE sqlite_sequence SET seq=? WHERE name='changes'", int64(math.MaxInt64-1))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	high := appendWindowEvent(t, store, changes.SettingsUpdated, "global")
	page := readWindow(t, store, "device", nil, 200)
	if len(page.Events) != 200 || page.Next.Position != 200 || page.Next.CycleComplete || page.Next.HighWatermark != high ||
		high != math.MaxInt64 {
		t.Fatalf("page size or int64 bound changed: count=%d next=%+v high=%d", len(page.Events), page.Next, high)
	}
	tail := readWindow(t, store, "device", &page.Next, 200)
	if len(tail.Events) != 1 || tail.Events[0].Sequence != high ||
		tail.Next.Position != high || tail.Next.HighWatermark != high || !tail.Next.CycleComplete {
		t.Fatalf("large sequence tail: %+v", tail)
	}
	for _, limit := range []int{0, 201} {
		if _, err := queryWindow(ctx, store, "device", nil, limit); !errors.Is(err, read.ErrInvalidChangePosition) {
			t.Fatalf("invalid limit %d: %v", limit, err)
		}
	}
	if _, err := queryWindow(ctx, store, "", nil, 2); !errors.Is(err, read.ErrInvalidChangePosition) {
		t.Fatalf("missing trusted device ID: %v", err)
	}
	bad := tail.Next
	bad.Position--
	if _, err := queryWindow(ctx, store, "device", &bad, 2); !errors.Is(err, read.ErrInvalidChangePosition) {
		t.Fatalf("finished position below its high water mark: %v", err)
	}
}

func TestChangeWindowFailsClosed(t *testing.T) {
	for _, test := range []struct {
		name string
		sql  string
	}{
		{"system-floor", "UPDATE system_state SET change_floor=x'31' WHERE id=1"},
		{"system-epoch", "UPDATE system_state SET sync_epoch='00000000-0000-0000-0000-000000000000' WHERE id=1"},
		{"event-type", "UPDATE changes SET type='unrecognized' WHERE change_seq=(SELECT max(change_seq) FROM changes)"},
		{"event-date", "UPDATE changes SET created_at='0000-01-01T00:00:00Z' WHERE change_seq=(SELECT max(change_seq) FROM changes)"},
		{"event-revision", "UPDATE changes SET revision=x'31' WHERE change_seq=(SELECT max(change_seq) FROM changes)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := setup(t)
			seed(t, f, 1)
			execSQL(t, f.s, test.sql)
			window, err := queryWindow(ctx, f.other, "device", nil, 200)
			if !errors.Is(err, read.ErrChangeWindowUnavailable) || window.Events != nil || window.Next != (read.ChangePosition{}) {
				t.Fatalf("damaged metadata emitted a partial result: %+v %v", window, err)
			}
		})
	}
	f := setup(t)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	window, err := queryWindow(canceled, f.s, "device", nil, 1)
	if !errors.Is(err, context.Canceled) || window.Events != nil || window.Next != (read.ChangePosition{}) {
		t.Fatalf("cancel did not stop the read: %+v %v", window, err)
	}
	if _, err := read.ReadChangeWindowTx(ctx, nil, "device", nil, 1); !errors.Is(err, changes.ErrInvalidTransaction) {
		t.Fatalf("missing transaction: %v", err)
	}
}

func TestChangeWindowRejectsBlobEpoch(t *testing.T) {
	f := setup(t)
	seed(t, f, 1)
	before := readWindow(t, f.other, "device", nil, 1)
	execSQL(t, f.s, "UPDATE system_state SET sync_epoch=CAST(sync_epoch AS BLOB) WHERE id=1")
	if got := scalar(t, f.other, "SELECT count(*) FROM system_state WHERE sync_epoch=CAST(? AS BLOB) AND typeof(sync_epoch)='blob'", before.Next.Epoch); got != 1 {
		t.Fatal("夹具未将同一 UUID 存为 BLOB")
	}
	for _, position := range []*read.ChangePosition{nil, &before.Next} {
		window, err := queryWindow(ctx, f.other, "device", position, 1)
		if !errors.Is(err, read.ErrChangeWindowUnavailable) || window.Events != nil || window.Next != (read.ChangePosition{}) {
			t.Fatalf("错误的 epoch 存储类型仍返回变更或游标: %+v %v", window, err)
		}
	}
}
