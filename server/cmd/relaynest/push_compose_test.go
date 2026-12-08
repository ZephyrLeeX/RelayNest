package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"relaynest/server/internal/changes"
	"relaynest/server/internal/devices"
	"relaynest/server/internal/push"
	"relaynest/server/internal/storage"
)

const (
	pushComposeTTL     = time.Minute
	pushComposeTimeout = 10 * time.Second
)

type pushComposeAlertDispatch func(context.Context, push.OPushAlertEnvelope) (push.AlertOutcome, error)

func (f pushComposeAlertDispatch) Dispatch(ctx context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
	return f(ctx, envelope)
}

func pushComposeFixture(t *testing.T) *botHTTPFixture {
	t.Helper()
	f := botHTTP(t, nil)
	alertCreateRegister(t, f, f.android.Token, "fcm", 7, 0)
	alertCreateRegister(t, f, f.android.Token, "opush", 11, 0)
	// 仅预置测试库的 vendor 资格，走真实注册 HTTP 和后续消息生产者。
	config := strings.Replace(assembledNotifications(0, "vendor"), `"expected_version":0,`, "", 1)
	f.sql(`INSERT INTO device_notification_settings(device_id,settings_version,updated_at,configuration) VALUES(?,3,?,?)`,
		alertCreateDevice, time.Now().UTC().Format(time.RFC3339Nano), config)
	return f
}

func pushComposeJobs(t *testing.T, f *botHTTPFixture, messageID string) (syncJob, alertJob push.Job) {
	t.Helper()
	for _, job := range syncCreateJobs(t, f) {
		if job.Snapshot.MessageID != messageID {
			continue
		}
		switch {
		case job.Snapshot.Purpose == "sync" && syncJob.Snapshot.ID == "":
			syncJob = job
		case job.Snapshot.Purpose == "alert" && alertJob.Snapshot.ID == "":
			alertJob = job
		default:
			t.Fatal("同一消息出现重复或未知用途的任务")
		}
	}
	if syncJob.Snapshot.ID == "" || alertJob.Snapshot.ID == "" {
		t.Fatalf("消息 %s 缺少双用途任务", messageID)
	}
	return syncJob, alertJob
}

func pushComposeSecondStore(t *testing.T, f *botHTTPFixture) *botHTTPFixture {
	t.Helper()
	store, err := storage.Open(context.Background(), storage.Config{Path: f.databasePath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	// 复用只读快照辅助函数，HTTP 仍由原 fixture 持有。
	return &botHTTPFixture{store: store}
}

func pushComposeScheduler(f *botHTTPFixture, syncClock, alertClock func() time.Time, syncDispatch assembledWorkerDispatch, alertDispatch pushComposeAlertDispatch, interval time.Duration) *push.PushScheduler {
	repo := push.NewJobRepository(f.store)
	return push.NewPushScheduler(
		push.NewSyncWorker(repo, syncClock, pushComposeTTL, syncDispatch),
		push.NewOPushAlertWorker(repo, alertClock, pushComposeTTL, alertDispatch),
		interval,
	)
}

// 让真实 Run 走完一轮，下一轮第一次取时立即取消，此时尚未进入下次 Reserve。
// 复用同一实例的适配器、时钟和 Run 占用，允许直接检查错误后的重启。
func pushComposeCycle(f *botHTTPFixture, syncClock, alertClock func() time.Time, syncDispatch assembledWorkerDispatch, alertDispatch pushComposeAlertDispatch) func() error {
	var stop context.CancelFunc
	var alertStepStarted bool
	scheduler := pushComposeScheduler(f, func() time.Time {
		if alertStepStarted {
			stop()
		}
		return syncClock()
	}, func() time.Time {
		alertStepStarted = true
		return alertClock()
	}, syncDispatch, alertDispatch, time.Nanosecond)
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), pushComposeTimeout)
		defer cancel()
		stop, alertStepStarted = cancel, false
		return scheduler.Run(ctx)
	}
}

func pushComposeRun(t *testing.T, run func() error) {
	t.Helper()
	if err := run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scheduler 未完成单轮并正常停止: %v", err)
	}
}

func pushComposeSyncEnvelope(t *testing.T, envelope push.SyncEnvelope, job push.Job) {
	t.Helper()
	snapshot := job.Snapshot
	want := push.SyncEnvelope{JobKey: snapshot.ID, Purpose: "sync", Provider: "fcm", TargetChangeSeq: snapshot.TargetChangeSeq, ExpiresAt: snapshot.ExpiresAt}
	if envelope != want {
		t.Fatalf("Sync 假适配器收到了错误的任务信封: %+v", envelope)
	}
}

func pushComposeAlertEnvelope(t *testing.T, envelope push.OPushAlertEnvelope, job push.Job) {
	t.Helper()
	want := push.OPushAlertEnvelope{JobKey: job.Snapshot.ID, Purpose: "alert", Provider: "opush", ExpiresAt: job.Snapshot.ExpiresAt}
	if envelope != want {
		t.Fatalf("Alert 假适配器收到了错误的任务信封: %+v", envelope)
	}
}

func pushComposeResult(t *testing.T, f *botHTTPFixture, original push.Job, state string, attempt int64, result string, at, next time.Time) {
	t.Helper()
	for _, job := range syncCreateJobs(t, f) {
		if job.Snapshot.ID != original.Snapshot.ID {
			continue
		}
		if job.Snapshot != original.Snapshot || job.State != state || job.Attempt != attempt || !job.NextAttemptAt.Equal(next) {
			t.Fatalf("%s 任务的快照或状态不符: state=%s attempt=%d next=%v", original.Snapshot.Purpose, job.State, job.Attempt, job.NextAttemptAt)
		}
		if n := alertCreateCount(t, f, `SELECT count(*) FROM push_jobs WHERE id=? AND result_kind=? AND result_at_ns=?
 AND lease_hash IS NULL AND lease_until_ns IS NULL AND length(attempt_lease_hash)=32
 AND attempt_lease_until_ns=? AND attempt_started_at_ns=?`,
			job.Snapshot.ID, result, at.UnixNano(), at.Add(pushComposeTTL).UnixNano(), at.UnixNano()); n != 1 {
			t.Fatalf("%s 任务缺少已提交的 fake 结果或尝试隔离字段", original.Snapshot.Purpose)
		}
		return
	}
	t.Fatalf("缺少 %s 持久任务", original.Snapshot.Purpose)
}

func TestAssembledPushComposeRetry(t *testing.T) {
	f := pushComposeFixture(t)
	bot := clientMessageBot(t, f)
	alertCreateGuardOrder(f, 1, 1)
	status, raw, h := syncCreateRequest(f, bot, false, clientMessageKey)
	message := syncCreateReceipt(t, status, raw, h, false)
	if message.BotID != bot.Bot.ID || message.BotSeq != "1" || message.Sender != "application" {
		t.Fatal("Bot 首创回执不符")
	}
	syncJob, alertJob := pushComposeJobs(t, f, message.ID)
	if len(syncCreateJobs(t, f)) != 2 || syncJob.Snapshot.SessionID != f.androidID || alertJob.Snapshot.SessionID != f.androidID {
		t.Fatal("首创应仅生成目标会话的两个用途")
	}
	watermark := alertCreateCount(t, f, `SELECT created_change_seq FROM messages WHERE id=?`, message.ID)
	alertCreateCheckJob(t, f, syncJob, message, watermark, alertCreateDevice, "sync", "fcm", 7, 3)
	alertCreateCheckJob(t, f, alertJob, message, watermark, alertCreateDevice, "alert", "opush", 11, 3)
	// 跨通道待办可能一直留在库里，单凭适配器调用次数无法发现。
	assertJobKeys := func(f *botHTTPFixture, phase string) {
		t.Helper()
		rows := syncMergeRows(t, f)
		_, hasSync := rows[syncJob.Snapshot.ID]
		_, hasAlert := rows[alertJob.Snapshot.ID]
		if len(rows) != 2 || !hasSync || !hasAlert {
			t.Fatalf("%s的待办键集合与首创不符: 总数=%d 原 Sync=%t 原 OPush Alert=%t", phase, len(rows), hasSync, hasAlert)
		}
	}
	assertJobKeys(f, "首创后")
	key := []string{f.instanceID, message.ID, f.androidID, "opush"}
	for i := range key {
		key[i] = base64.RawURLEncoding.EncodeToString([]byte(key[i]))
	}
	if alertJob.Snapshot.ID != "alert:"+strings.Join(key, ":") {
		t.Fatal("Alert 键未绑定原实例、原消息、目标会话及通道")
	}
	beforeReplay := alertCreateDBState(t, f)
	status, replay, h := syncCreateRequest(f, bot, false, clientMessageKey)
	syncCreateReceipt(t, status, replay, h, false)
	if replay != raw || beforeReplay != alertCreateDBState(t, f) {
		t.Fatal("首创重放改变了回执或持久状态")
	}
	business := syncAttemptBusinessState(t, f)
	now := alertJob.Snapshot.CreatedAt.Add(time.Second)
	clock := func() time.Time { return now }
	var calls []string
	syncDispatch := func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		pushComposeSyncEnvelope(t, envelope, syncJob)
		calls = append(calls, "sync")
		return push.SyncAccepted, nil
	}
	alertDispatch := func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		pushComposeAlertEnvelope(t, envelope, alertJob)
		calls = append(calls, "alert")
		if len(calls) == 2 {
			pushComposeResult(t, f, syncJob, "accepted", 1, "accepted", now, syncJob.NextAttemptAt)
			return push.AlertAccepted, context.DeadlineExceeded
		}
		return push.AlertAccepted, nil
	}
	pushComposeRun(t, pushComposeCycle(f, clock, clock, syncDispatch, alertDispatch))
	assertJobKeys(f, "unknown 结果提交后")
	other := pushComposeSecondStore(t, f)
	retry := now.Add(10 * time.Second)
	pushComposeResult(t, other, alertJob, "queued", 1, "unknown_delivery", now, retry)
	assertJobKeys(other, "重新打开后")
	if !reflect.DeepEqual(calls, []string{"sync", "alert"}) {
		t.Fatal("第一次周期没有按顺序运行两种用途", calls)
	}

	// 新实例从同一 SQLite 读回退避时刻，两次提前轮询均无写入或跨通道补发。
	run := pushComposeCycle(other, clock, clock, syncDispatch, alertDispatch)
	before := alertCreateDBState(t, other)
	pushComposeRun(t, run)
	now = retry.Add(-time.Nanosecond)
	pushComposeRun(t, run)
	if len(calls) != 2 || before != alertCreateDBState(t, other) {
		t.Fatal("退避期间意外派发或变更持久状态", calls)
	}
	now = retry
	pushComposeRun(t, run)
	if !reflect.DeepEqual(calls, []string{"sync", "alert", "alert"}) {
		t.Fatal("重试未局限于原 OPush 键和用途", calls)
	}
	pushComposeResult(t, other, alertJob, "accepted", 2, "accepted", now, retry)
	pushComposeResult(t, other, syncJob, "accepted", 1, "accepted", syncJob.Snapshot.CreatedAt.Add(time.Second), syncJob.NextAttemptAt)
	assertJobKeys(other, "重试成功后")
	if business != syncAttemptBusinessState(t, other) {
		t.Fatal("推送结果改变了业务消息、回执、共享已读或注册")
	}
	final := alertCreateDBState(t, other)
	status, replay, h = syncCreateRequest(f, bot, false, clientMessageKey)
	syncCreateReceipt(t, status, replay, h, false)
	pushComposeRun(t, run)
	assertJobKeys(other, "结果落库后重放并轮询后")
	if replay != raw || len(calls) != 3 || final != alertCreateDBState(t, other) {
		t.Fatal("结果落库后重放改变状态或重新派发")
	}
}

func TestAssembledPushComposeSourceRead(t *testing.T) {
	for _, window := range []struct {
		name    string
		trigger int
		attempt int64
	}{
		{"before-begin", 2, 0},
		{"before-check", 3, 1},
	} {
		for _, reason := range []string{"read", "missing"} {
			t.Run(window.name+"/"+reason, func(t *testing.T) {
				f := pushComposeFixture(t)
				bot := clientMessageBot(t, f)
				status, raw, h := syncCreateRequest(f, bot, false, clientMessageKey)
				message := syncCreateReceipt(t, status, raw, h, false)
				syncJob, alertJob := pushComposeJobs(t, f, message.ID)
				snapshot := alertJob.Snapshot
				if reason == "missing" {
					// 只用 SQL 夹具模拟缺行，不驱动生产保留期任务。
					f.sql(`CREATE TABLE compose_saved_source AS SELECT * FROM messages WHERE id=?`, message.ID)
				}
				now := snapshot.CreatedAt.Add(time.Second)
				clock := func() time.Time { return now }
				reads, syncCalls, alertCalls := 0, 0, 0
				expectedSync := syncJob
				var expectedAlert push.Job
				var before map[string][]any
				var business [32]byte
				alertClock := func() time.Time {
					reads++
					if reads == window.trigger {
						switch reason {
						case "read":
							status, raw, h := readPut(f, snapshot.BotID, snapshot.BotSeq)
							if got := assertReadReceipt(t, snapshot.BotID, status, raw, h); got.Read.Seq != message.BotSeq {
								t.Fatal("真实共享已读接口未推进到源消息水位")
							}
						case "missing":
							f.sql(`DELETE FROM messages WHERE id=?`, snapshot.MessageID)
							if alertCreateCount(t, f, `SELECT count(*) FROM messages WHERE id=?`, snapshot.MessageID) != 0 {
								t.Fatal("缺失源夹具仍有消息行")
							}
						}
						before = syncMergeRows(t, f)
						business = syncAttemptBusinessState(t, f)
					}
					return now
				}
				run := pushComposeCycle(f, clock, alertClock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
					syncCalls++
					pushComposeSyncEnvelope(t, envelope, expectedSync)
					return push.SyncAccepted, nil
				}, func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
					alertCalls++
					pushComposeAlertEnvelope(t, envelope, expectedAlert)
					return push.AlertAccepted, nil
				})
				pushComposeRun(t, run)
				row := before[snapshot.ID]
				if reads != window.trigger+1 || syncCalls != 1 || alertCalls != 0 ||
					len(row) != 26 || row[4] != "leased" || row[5] != window.attempt ||
					row[19] == nil || row[20] != now.Add(pushComposeTTL).UnixNano() || row[24] != nil || row[25] != nil {
					t.Fatal("未命中预期取证窗口或已有 Alert 派发", reads, syncCalls, alertCalls)
				}
				if window.attempt == 0 && (row[21] != nil || row[22] != nil || row[23] != nil) ||
					window.attempt == 1 && (row[21] == nil || row[22] != row[20] || row[23] != now.UnixNano()) {
					t.Fatal("终止前尝试字段与 Begin 窗口不符")
				}
				// 完整 26 列、另一用途与业务表都以实际写入正证据后的状态为基线。
				row[4], row[19], row[20] = "suppressed", nil, nil
				if !reflect.DeepEqual(before, syncMergeRows(t, f)) || business != syncAttemptBusinessState(t, f) {
					t.Fatal("Drop 超出 state 和租约两列的持久修改")
				}
				pushComposeResult(t, f, syncJob, "accepted", 1, "accepted", now, syncJob.NextAttemptAt)

				// 人工恢复源／未读只用作持久抑制的反证，生产共享已读依旧只能前进。
				if reason == "missing" {
					f.sql(`INSERT INTO messages SELECT * FROM compose_saved_source`)
				} else {
					f.sql(`UPDATE bot_read_states SET read_seq=0 WHERE bot_id=?`, snapshot.BotID)
				}
				now = now.Add(pushComposeTTL + time.Nanosecond)
				final := alertCreateDBState(t, f)
				pushComposeRun(t, run)
				pushComposeRun(t, run)
				if syncCalls != 1 || alertCalls != 0 || final != alertCreateDBState(t, f) {
					t.Fatal("越过原租约后已终止提醒复活或重复派发")
				}

				// 同设备的下一条真实消息仍在两种用途上独立工作。
				status, raw, h = syncCreateRequest(f, bot, false, alertCreateNextKey)
				next := syncCreateReceipt(t, status, raw, h, false)
				expectedSync, expectedAlert = pushComposeJobs(t, f, next.ID)
				pushComposeRun(t, run)
				pushComposeResult(t, f, expectedSync, "accepted", 1, "accepted", now, expectedSync.NextAttemptAt)
				pushComposeResult(t, f, expectedAlert, "accepted", 1, "accepted", now, expectedAlert.NextAttemptAt)
				if syncCalls != 2 || alertCalls != 1 || !reflect.DeepEqual(row, syncMergeRows(t, f)[snapshot.ID]) {
					t.Fatal("处理新任务时改变了已终止提醒或重复派发")
				}
			})
		}
	}
}

func TestAssembledPushComposeLeaseRotationDelaysNewAlert(t *testing.T) {
	f := pushComposeFixture(t)
	bot := clientMessageBot(t, f)
	status, raw, h := syncCreateRequest(f, bot, false, clientMessageKey)
	first := syncCreateReceipt(t, status, raw, h, false)
	firstSync, firstAlert := pushComposeJobs(t, f, first.ID)
	other := pushComposeSecondStore(t, f)

	oldNow := firstAlert.Snapshot.CreatedAt.Add(time.Second)
	oldClock := func() time.Time { return oldNow }
	entered := make(chan push.OPushAlertEnvelope, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	var runErr error
	var oldSyncCalls []push.SyncEnvelope
	unblock := sync.OnceFunc(func() { close(release) })
	run := pushComposeCycle(f, oldClock, oldClock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		oldSyncCalls = append(oldSyncCalls, envelope)
		return push.SyncAccepted, nil
	}, func(ctx context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		entered <- envelope
		select {
		case <-release:
			return push.AlertTargetInvalid, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	go func() {
		defer close(done)
		runErr = run()
	}()
	t.Cleanup(func() {
		unblock()
		select {
		case <-done:
		case <-time.After(pushComposeTimeout):
			t.Error("原 Scheduler 未退出")
		}
	})
	select {
	case envelope := <-entered:
		pushComposeAlertEnvelope(t, envelope, firstAlert)
	case <-done:
		t.Fatalf("第一轮提前退出: %v", runErr)
	case <-time.After(pushComposeTimeout):
		t.Fatal("原 Scheduler 未进入 Alert adapter")
	}
	pushComposeResult(t, other, firstSync, "accepted", 1, "accepted", oldNow, firstSync.NextAttemptAt)
	oldID := firstAlert.Snapshot.ID
	oldRow := syncMergeRows(t, other)[oldID]
	if oldRow[4] != "leased" || oldRow[5] != int64(1) || oldRow[20] != oldNow.Add(pushComposeTTL).UnixNano() || oldRow[24] != nil {
		t.Fatal("在途 Alert 缺少真实设备租约和尝试")
	}

	// 原 adapter 仍被阻塞时，真实注册 HTTP 能写入新版本，随后真实 Bot 首创产生新任务。
	alertCreateRegister(t, f, f.android.Token, "opush", 12, 11)
	status, raw, h = syncCreateRequest(f, bot, false, alertCreateNextKey)
	second := syncCreateReceipt(t, status, raw, h, false)
	secondSync, secondAlert := pushComposeJobs(t, other, second.ID)
	if secondAlert.Snapshot.RegistrationVersion != 12 || secondAlert.Snapshot.DeviceID != firstAlert.Snapshot.DeviceID || secondAlert.Snapshot.ID == oldID {
		t.Fatal("新消息未获得同设备的新注册版本与独立任务键")
	}
	now := secondAlert.Snapshot.CreatedAt
	if now.Before(oldNow) {
		now = oldNow
	}
	clock := func() time.Time { return now }
	var calls []string
	contend := pushComposeCycle(other, clock, clock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		calls = append(calls, "sync")
		pushComposeSyncEnvelope(t, envelope, secondSync)
		return push.SyncAccepted, nil
	}, func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		calls = append(calls, "alert")
		pushComposeAlertEnvelope(t, envelope, secondAlert)
		return push.AlertAccepted, nil
	})
	before := alertCreateDBState(t, other)
	pushComposeRun(t, contend)
	if len(calls) != 0 || before != alertCreateDBState(t, other) {
		t.Fatal("独立 Store 的竞争者突破了同设备在途租约")
	}
	// 在原租约仍有效时放行迟到结果，独立检验注册版本 fencing。
	unblock()
	select {
	case <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatal(runErr)
		}
	case <-time.After(pushComposeTimeout):
		t.Fatal("原 Scheduler 未完成迟到结果处理")
	}
	if before != alertCreateDBState(t, other) || len(oldSyncCalls) != 1 {
		t.Fatal("旧注册的迟到结果改变了任务、当前注册或业务数据")
	}
	pushComposeSyncEnvelope(t, oldSyncCalls[0], firstSync)

	now = oldNow.Add(pushComposeTTL + time.Nanosecond)
	business := syncAttemptBusinessState(t, other)
	if !now.Before(firstAlert.Snapshot.ExpiresAt) {
		t.Fatal("旧租约到期后的第一轮必须早于旧提醒期限")
	}
	pushComposeRun(t, contend)
	if !reflect.DeepEqual(calls, []string{"sync", "alert"}) {
		t.Fatal("旧租约结束后首轮未派发两个新待办", calls)
	}
	pushComposeResult(t, other, secondSync, "accepted", 1, "accepted", now, secondSync.NextAttemptAt)
	pushComposeResult(t, other, secondAlert, "accepted", 1, "accepted", now, secondAlert.NextAttemptAt)

	// 回收只清除旧任务的租约，保留原快照、尝试和期限。
	wantOld := append([]any(nil), oldRow...)
	wantOld[4], wantOld[19], wantOld[20] = "queued", nil, nil
	afterDispatch := alertCreateDBState(t, other)
	if !reflect.DeepEqual(wantOld, syncMergeRows(t, other)[oldID]) || business != syncAttemptBusinessState(t, other) {
		t.Fatal("回收覆盖了旧任务快照、尝试字段或业务数据")
	}

	// 下一轮和旧提醒到期时都不能再次占位、派发或清理旧任务。
	for _, at := range []time.Time{now.Add(pushComposeTTL + time.Nanosecond), firstAlert.Snapshot.ExpiresAt} {
		now = at
		if !now.Before(secondAlert.Snapshot.ExpiresAt) {
			t.Fatal("测试未建立新旧任务期限差")
		}
		pushComposeRun(t, contend)
		if !reflect.DeepEqual(calls, []string{"sync", "alert"}) || afterDispatch != alertCreateDBState(t, other) {
			t.Fatal("旧提醒期限前后再次派发或改写了持久状态", calls)
		}
	}
}

func TestAssembledPushComposeModeCAS(t *testing.T) {
	const vendorVersion = 3
	const noneVersion = vendorVersion + 1

	f := pushComposeFixture(t)
	other := pushComposeSecondStore(t, f)
	bot := clientMessageBot(t, f)
	status, raw, headers := syncCreateRequest(f, bot, false, clientMessageKey)
	first := syncCreateReceipt(t, status, raw, headers, false)
	firstSync, firstAlert := pushComposeJobs(t, other, first.ID)
	if firstSync.Snapshot.SettingsVersion != vendorVersion || firstAlert.Snapshot.SettingsVersion != vendorVersion {
		t.Fatal("切换前的双用途快照未记录 vendor 版本")
	}

	oldNow := firstAlert.Snapshot.CreatedAt.Add(time.Second)
	leaseUntil := oldNow.Add(pushComposeTTL)
	oldClock := func() time.Time { return oldNow }
	entered := make(chan push.OPushAlertEnvelope, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var runErr error
	var firstSyncCalls []push.SyncEnvelope
	run := pushComposeCycle(f, oldClock, oldClock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		firstSyncCalls = append(firstSyncCalls, envelope)
		return push.SyncAccepted, nil
	}, func(ctx context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		entered <- envelope
		select {
		case <-release:
			return push.AlertTargetInvalid, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	go func() {
		defer close(done)
		runErr = run()
	}()
	t.Cleanup(func() {
		unblock()
		select {
		case <-done:
		case <-time.After(pushComposeTimeout):
			t.Error("原 Scheduler 未退出")
		}
	})
	select {
	case envelope := <-entered:
		pushComposeAlertEnvelope(t, envelope, firstAlert)
	case <-done:
		t.Fatalf("第一轮提前退出: %v", runErr)
	case <-time.After(pushComposeTimeout):
		t.Fatal("原 Scheduler 未进入 Alert adapter")
	}
	if len(firstSyncCalls) != 1 {
		t.Fatal("旧消息的 Sync 未在在途 Alert 前派发")
	}
	pushComposeSyncEnvelope(t, firstSyncCalls[0], firstSync)
	pushComposeResult(t, other, firstSync, "accepted", 1, "accepted", oldNow, firstSync.NextAttemptAt)
	oldJobs := syncMergeRows(t, other)
	if len(oldJobs) != 2 || alertCreateCount(t, other, `SELECT count(*) FROM push_jobs WHERE id=? AND state='leased'
 AND attempt=1 AND length(lease_hash)=32 AND lease_until_ns=?
 AND attempt_lease_hash=lease_hash AND attempt_lease_until_ns=lease_until_ns AND attempt_started_at_ns=?
 AND result_kind IS NULL AND result_at_ns IS NULL`, firstAlert.Snapshot.ID, leaseUntil.UnixNano(), oldNow.UnixNano()) != 1 {
		t.Fatal("切换前缺少原始待办或在途 Alert 租约")
	}
	registrations := func() string {
		t.Helper()
		var state string
		if err := other.store.Read(context.Background(), func(tx *sql.Tx) error {
			// 私有注册值只在内存中比较，失败时不打印。
			return tx.QueryRow(`SELECT json_group_array(json_array(session_id,provider,registration_version,typeof(token),hex(token),updated_at))
 FROM (SELECT * FROM device_push_registrations ORDER BY session_id,provider)`).Scan(&state)
		}); err != nil {
			t.Fatal(err)
		}
		return state
	}
	oldRegistrations := registrations()
	changeCount := alertCreateCount(t, other, `SELECT count(*) FROM changes`)

	before := alertCreateDBState(t, other)
	status, raw, headers = f.admin("PUT", assembledNotificationsPath, assembledNotifications(vendorVersion-1, "none"))
	conflict := assertAssembledPush(t, status, http.StatusConflict, raw, headers, "SETTINGS_CONFLICT")
	if string(conflict["latest_settings_version"]) != "3" || string(conflict["recovery_path"]) != `"/devices/current/notifications"` ||
		string(conflict["retryable"]) != "false" || before != alertCreateDBState(t, other) {
		t.Fatal("错误版本 CAS 的恢复信息或 SQLite 状态不符")
	}

	status, raw, headers = f.admin("PUT", assembledNotificationsPath, assembledNotifications(vendorVersion, "none"))
	assertAssembledPush(t, status, http.StatusOK, raw, headers, "")
	var applied devices.NotificationSettingsState
	if err := json.Unmarshal([]byte(raw), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Settings.DeviceID != alertCreateDevice || applied.Settings.SettingsVersion != noneVersion ||
		applied.Settings.NotifyChannel != "none" || applied.Settings.NotifyProvider != nil {
		t.Fatal("正确版本 CAS 未返回新模式")
	}
	if alertCreateCount(t, other, `SELECT count(*) FROM device_notification_settings
 WHERE device_id=? AND settings_version=? AND json_extract(configuration,'$.notify_channel')='none'
 AND json_type(configuration,'$.notify_provider')='null'`, alertCreateDevice, noneVersion) != 1 ||
		alertCreateCount(t, other, `SELECT count(*) FROM changes WHERE type=? AND entity_id=? AND revision=? AND bot_id IS NULL`,
			changes.DeviceNotificationsUpdated, alertCreateDevice, noneVersion) != 1 ||
		alertCreateCount(t, other, `SELECT count(*) FROM changes`) != changeCount+1 ||
		oldRegistrations != registrations() || !reflect.DeepEqual(oldJobs, syncMergeRows(t, other)) {
		t.Fatal("成功切换未原子持久化偏好和唯一 typed change，或改写了旧注册和待办")
	}

	before = alertCreateDBState(t, other)
	status, raw, headers = f.admin("PUT", assembledNotificationsPath, assembledNotifications(noneVersion, "vendor"))
	assertAssembledPush(t, status, http.StatusUnprocessableEntity, raw, headers, "PROVIDER_NOT_READY")
	if before != alertCreateDBState(t, other) {
		t.Fatal("未就绪厂商重入改写了 SQLite 状态")
	}

	status, raw, headers = syncCreateRequest(f, bot, false, alertCreateNextKey)
	second := syncCreateReceipt(t, status, raw, headers, false)
	var secondSync push.Job
	for _, job := range syncCreateJobs(t, other) {
		if job.Snapshot.MessageID == second.ID && job.Snapshot.Purpose == "sync" {
			secondSync = job
		}
	}
	fresh := secondSync.Snapshot
	rows := syncMergeRows(t, other)
	if fresh.ID == "" || fresh.Provider != "fcm" || fresh.AlertEligible || fresh.SettingsVersion != noneVersion ||
		fresh.SessionID != firstSync.Snapshot.SessionID || fresh.DeviceID != firstSync.Snapshot.DeviceID ||
		fresh.RegistrationVersion != firstSync.Snapshot.RegistrationVersion || secondSync.State != "queued" || secondSync.Attempt != 0 ||
		len(rows) != 3 || rows[fresh.ID] == nil ||
		!reflect.DeepEqual(oldJobs[firstSync.Snapshot.ID], rows[firstSync.Snapshot.ID]) ||
		!reflect.DeepEqual(oldJobs[firstAlert.Snapshot.ID], rows[firstAlert.Snapshot.ID]) {
		t.Fatal("切换后待办键集合或新 Sync 快照不符")
	}

	now := oldNow
	if now.Before(secondSync.NextAttemptAt) {
		now = secondSync.NextAttemptAt
	}
	if !now.Before(leaseUntil) {
		t.Fatal("新待办须在原租约有效期内到期可领")
	}
	clock := func() time.Time { return now }
	var syncCalls []push.SyncEnvelope
	var alertCalls int
	contend := pushComposeCycle(other, clock, clock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		syncCalls = append(syncCalls, envelope)
		return push.SyncAccepted, nil
	}, func(_ context.Context, _ push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		alertCalls++
		return push.AlertAccepted, nil
	})
	before = alertCreateDBState(t, other)
	pushComposeRun(t, contend)
	if len(syncCalls) != 0 || alertCalls != 0 || before != alertCreateDBState(t, other) {
		t.Fatal("另一 Store 在旧租约有效期内派发或改写了待办")
	}

	unblock()
	select {
	case <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatal(runErr)
		}
	case <-time.After(pushComposeTimeout):
		t.Fatal("原 Scheduler 未处理旧设置版本的无效目标结果")
	}
	if before != alertCreateDBState(t, other) {
		t.Fatal("旧设置版本的迟到结果污染了当前 SQLite 状态")
	}

	now = leaseUntil
	if !now.Before(firstAlert.Snapshot.ExpiresAt) || !now.Before(fresh.ExpiresAt) {
		t.Fatal("租约到期检查须早于旧 Alert 和新 Sync 的期限")
	}
	business := syncAttemptBusinessState(t, other)
	pushComposeRun(t, contend)
	if len(syncCalls) != 1 || alertCalls != 0 {
		t.Fatal("原租约结束后未仅派发新 Sync")
	}
	pushComposeSyncEnvelope(t, syncCalls[0], secondSync)
	pushComposeResult(t, other, secondSync, "accepted", 1, "accepted", now, secondSync.NextAttemptAt)

	after := syncMergeRows(t, other)
	old := after[firstAlert.Snapshot.ID]
	if len(after) != 3 || old == nil || !reflect.DeepEqual(rows[firstSync.Snapshot.ID], after[firstSync.Snapshot.ID]) ||
		business != syncAttemptBusinessState(t, other) {
		t.Fatal("租约恢复改变了原待办键集合、旧 Sync 或业务数据")
	}
	wantOld := append([]any(nil), oldJobs[firstAlert.Snapshot.ID]...)
	wantOld[4], wantOld[19], wantOld[20] = old[4], old[19], old[20]
	if !reflect.DeepEqual(wantOld, old) {
		t.Fatal("租约恢复改变了旧 Alert 快照、尝试、结果或期限")
	}
	t.Logf("租约结束后的旧设置版本 Alert 状态=%s，新租约=%t", old[4], old[20] == now.Add(pushComposeTTL).UnixNano())
}

func TestAssembledPushComposeSQLRecovery(t *testing.T) {
	f := pushComposeFixture(t)
	bot := clientMessageBot(t, f)
	status, raw, h := syncCreateRequest(f, bot, false, clientMessageKey)
	message := syncCreateReceipt(t, status, raw, h, false)
	syncJob, alertJob := pushComposeJobs(t, f, message.ID)
	f.sql(`CREATE TRIGGER compose_result_fault AFTER UPDATE OF result_kind ON push_jobs
 WHEN NEW.purpose='alert' AND NEW.result_kind IS NOT NULL
 BEGIN SELECT RAISE(ABORT, 'synthetic compose result failure'); END`)
	business := syncAttemptBusinessState(t, f)
	start := alertJob.Snapshot.CreatedAt.Add(time.Second)
	now := start
	clock := func() time.Time { return now }
	var beforeApply [32]byte
	syncCalls, alertCalls := 0, 0
	run := pushComposeCycle(f, clock, clock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		syncCalls++
		pushComposeSyncEnvelope(t, envelope, syncJob)
		return push.SyncAccepted, nil
	}, func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		alertCalls++
		pushComposeAlertEnvelope(t, envelope, alertJob)
		beforeApply = alertCreateDBState(t, f)
		return push.AlertAccepted, nil
	})
	if err := run(); err == nil || !strings.Contains(err.Error(), "synthetic compose result failure") {
		t.Fatalf("Scheduler 未传播真实结果 SQL 错误: %v", err)
	}
	other := pushComposeSecondStore(t, f)
	if syncCalls != 1 || alertCalls != 1 || beforeApply != alertCreateDBState(t, other) {
		t.Fatal("结果事务失败后发生部分写入或意外重调")
	}
	row := syncMergeRows(t, other)[alertJob.Snapshot.ID]
	if row[4] != "leased" || row[5] != int64(1) || row[20] != start.Add(pushComposeTTL).UnixNano() || row[24] != nil || row[25] != nil {
		t.Fatal("失败后未保留原租约和首次尝试")
	}
	pushComposeResult(t, other, syncJob, "accepted", 1, "accepted", start, syncJob.NextAttemptAt)

	f.sql(`DROP TRIGGER compose_result_fault`)
	before := alertCreateDBState(t, other)
	pushComposeRun(t, run)
	if alertCalls != 1 || before != alertCreateDBState(t, other) {
		t.Fatal("取消故障后在原租期内提前恢复")
	}
	now = start.Add(pushComposeTTL + time.Nanosecond)
	pushComposeRun(t, run)
	pushComposeResult(t, other, alertJob, "accepted", 2, "accepted", now, alertJob.NextAttemptAt)
	if syncCalls != 1 || alertCalls != 2 || business != syncAttemptBusinessState(t, other) {
		t.Fatal("租期恢复重复 Sync、漏掉 Alert 或改变了业务消息")
	}
}

func pushComposeAssertTwoJobKeys(t *testing.T, f *botHTTPFixture, syncJob, alertJob push.Job) {
	t.Helper()
	rows := syncMergeRows(t, f)
	if len(rows) != 2 || rows[syncJob.Snapshot.ID] == nil || rows[alertJob.Snapshot.ID] == nil {
		t.Fatalf("待办键集合应只包含首创的 FCM Sync 和 OPush Alert，实际 %d 条", len(rows))
	}
}

func TestAssembledPushComposeExhaustion(t *testing.T) {
	f := pushComposeFixture(t)
	bot := clientMessageBot(t, f)
	status, raw, headers := syncCreateRequest(f, bot, false, clientMessageKey)
	message := syncCreateReceipt(t, status, raw, headers, false)
	syncJob, alertJob := pushComposeJobs(t, f, message.ID)
	pushComposeAssertTwoJobKeys(t, f, syncJob, alertJob)
	business := syncAttemptBusinessState(t, f)

	now := alertJob.Snapshot.CreatedAt.Add(time.Second)
	startedAt := now
	clock := func() time.Time { return now }
	var syncCalls, alertCalls int
	dispatchSync := func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
		pushComposeSyncEnvelope(t, envelope, syncJob)
		syncCalls++
		return push.SyncAccepted, nil
	}
	dispatchAlert := func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
		pushComposeAlertEnvelope(t, envelope, alertJob)
		alertCalls++
		return push.AlertUnknownDelivery, nil
	}
	pushComposeRun(t, pushComposeCycle(f, clock, clock, dispatchSync, dispatchAlert))
	other := pushComposeSecondStore(t, f)
	run := pushComposeCycle(other, clock, clock, dispatchSync, dispatchAlert)
	pushComposeResult(t, other, syncJob, "accepted", 1, "accepted", startedAt, syncJob.NextAttemptAt)

	// 七次退避之后，第八次仍用原提醒信封派发，但不再排重试。
	delays := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second,
		160 * time.Second, 320 * time.Second, 10 * time.Minute}
	for i, delay := range delays {
		attempt := int64(i + 1)
		if alertCalls != int(attempt) || syncCalls != 1 {
			t.Fatalf("第 %d 次退避的派发计数不符，Sync=%d Alert=%d", attempt, syncCalls, alertCalls)
		}
		pushComposeResult(t, other, alertJob, "queued", attempt, "unknown_delivery", now, now.Add(delay))
		pushComposeAssertTwoJobKeys(t, other, syncJob, alertJob)
		_, persisted := pushComposeJobs(t, other, message.ID)
		next := persisted.NextAttemptAt
		before := alertCreateDBState(t, other)
		now = next.Add(-time.Nanosecond)
		pushComposeRun(t, run)
		if syncCalls != 1 || alertCalls != int(attempt) || before != alertCreateDBState(t, other) {
			t.Fatalf("第 %d 次退避提前触发或改写了持久状态", attempt)
		}
		now = next
		pushComposeRun(t, run)
	}

	if syncCalls != 1 || alertCalls != 8 {
		t.Fatalf("耗尽派发计数不符，Sync=%d Alert=%d", syncCalls, alertCalls)
	}
	pushComposeResult(t, other, alertJob, "degraded", 8, "unknown_delivery", now, now)
	pushComposeResult(t, other, syncJob, "accepted", 1, "accepted", startedAt, syncJob.NextAttemptAt)
	pushComposeAssertTwoJobKeys(t, other, syncJob, alertJob)
	if business != syncAttemptBusinessState(t, other) {
		t.Fatal("推送耗尽改写了消息、业务投递、回执、共享已读或注册")
	}

	// 超过最大退避且仍在原期限内，避免用期限掩盖多出的第九次派发。
	now = now.Add(10*time.Minute + time.Nanosecond)
	if !now.Before(alertJob.Snapshot.ExpiresAt) {
		t.Fatal("耗尽后的复查必须早于 Alert 原期限")
	}
	final := alertCreateDBState(t, other)
	pushComposeRun(t, run)
	if syncCalls != 1 || alertCalls != 8 || final != alertCreateDBState(t, other) {
		t.Fatal("耗尽后再次派发或改写了 SQLite 状态")
	}
	status, replay, headers := syncCreateRequest(f, bot, false, clientMessageKey)
	syncCreateReceipt(t, status, replay, headers, false)
	pushComposeRun(t, run)
	pushComposeAssertTwoJobKeys(t, other, syncJob, alertJob)
	if replay != raw || syncCalls != 1 || alertCalls != 8 || final != alertCreateDBState(t, other) {
		t.Fatal("耗尽后的同键重放改变了回执、业务或推送")
	}
}

func TestAssembledPushComposeExpiry(t *testing.T) {
	for _, tc := range []struct {
		name           string
		delta          time.Duration
		finishAtExpiry bool
	}{
		{name: "before", delta: -time.Nanosecond},
		{name: "exact"},
		{name: "after", delta: time.Nanosecond},
		{name: "result_at_expiry", delta: -time.Nanosecond, finishAtExpiry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := pushComposeFixture(t)
			bot := clientMessageBot(t, f)
			status, raw, headers := syncCreateRequest(f, bot, false, clientMessageKey)
			message := syncCreateReceipt(t, status, raw, headers, false)
			other := pushComposeSecondStore(t, f)
			syncJob, alertJob := pushComposeJobs(t, other, message.ID)
			pushComposeAssertTwoJobKeys(t, other, syncJob, alertJob)
			expiry := alertJob.Snapshot.ExpiresAt
			start := expiry.Add(tc.delta)
			if !expiry.Equal(syncJob.Snapshot.ExpiresAt) || syncJob.State != "queued" || alertJob.State != "queued" ||
				syncJob.Attempt != 0 || alertJob.Attempt != 0 ||
				!syncJob.NextAttemptAt.Before(start) || !alertJob.NextAttemptAt.Before(start) {
				t.Fatal("期限试验必须使用真实首创且已到派发时间的双用途待办")
			}
			now := start
			clock := func() time.Time { return now }
			before := alertCreateDBState(t, other)
			business := syncAttemptBusinessState(t, other)
			var beforeLateResult [32]byte
			var syncCalls, alertCalls int
			run := pushComposeCycle(other, clock, clock, func(_ context.Context, envelope push.SyncEnvelope) (push.SyncOutcome, error) {
				pushComposeSyncEnvelope(t, envelope, syncJob)
				syncCalls++
				return push.SyncAccepted, nil
			}, func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
				pushComposeAlertEnvelope(t, envelope, alertJob)
				alertCalls++
				if tc.finishAtExpiry {
					// 此处开始时原 lease 有效，只推进 fake 返回后 Apply 使用的时钟。
					beforeLateResult = alertCreateDBState(t, other)
					now = expiry
				}
				return push.AlertUnknownDelivery, nil
			})
			pushComposeRun(t, run)
			pushComposeAssertTwoJobKeys(t, other, syncJob, alertJob)
			if !start.Before(expiry) {
				if syncCalls != 0 || alertCalls != 0 || before != alertCreateDBState(t, other) {
					t.Fatal("已到期限的排队任务被派发或改写")
				}
				return
			}

			if syncCalls != 1 || alertCalls != 1 || business != syncAttemptBusinessState(t, other) {
				t.Fatal("期限前一纳秒未分别派发一次，或改写了业务数据")
			}
			pushComposeResult(t, other, syncJob, "accepted", 1, "accepted", start, syncJob.NextAttemptAt)
			if tc.finishAtExpiry {
				if alertCreateCount(t, other, `SELECT count(*) FROM push_jobs WHERE id=? AND state='leased'
 AND length(lease_hash)=32 AND lease_until_ns>? AND attempt=1 AND attempt_started_at_ns=?
 AND attempt_lease_hash=lease_hash AND attempt_lease_until_ns=lease_until_ns
 AND result_kind IS NULL AND result_at_ns IS NULL`, alertJob.Snapshot.ID, expiry.UnixNano(), start.UnixNano()) != 1 ||
					beforeLateResult != alertCreateDBState(t, other) {
					t.Fatal("期限瞬间的迟到结果改写了仍有效的租约或其他持久数据")
				}
			} else {
				// 期限前仍可派发和记录结果，退避时间越过期限则直接降级。
				pushComposeResult(t, other, alertJob, "degraded", 1, "unknown_delivery", start, alertJob.NextAttemptAt)
			}
			final := alertCreateDBState(t, other)
			now = expiry.Add(time.Nanosecond)
			pushComposeRun(t, run)
			if syncCalls != 1 || alertCalls != 1 || final != alertCreateDBState(t, other) {
				t.Fatal("越过原期限后再次派发或改写了持久状态")
			}
		})
	}
}
