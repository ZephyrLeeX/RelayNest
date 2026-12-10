package main

import (
	"context"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/push"
)

func newPushSourceReadFixture(t *testing.T) (f, observer *botHTTPFixture, syncJob, alertJob push.Job) {
	t.Helper()
	f = pushComposeFixture(t)
	observer = pushComposeSecondStore(t, f)
	bot := clientMessageBot(t, f)
	status, raw, headers := syncCreateRequest(f, bot, false, clientMessageKey)
	message := syncCreateReceipt(t, status, raw, headers, false)
	syncJob, alertJob = pushComposeJobs(t, observer, message.ID)
	pushComposeAssertTwoJobKeys(t, observer, syncJob, alertJob)
	return f, observer, syncJob, alertJob
}

func changePushSourceRead(t *testing.T, f, observer *botHTTPFixture, snapshot push.JobSnapshot, reason string) {
	t.Helper()
	switch reason {
	case "missing":
		// 只模拟缺行，真实历史清理由 BE-07-01 验证。
		f.sql("DELETE FROM messages WHERE id=?", snapshot.MessageID)
		if got := alertCreateCount(t, observer, "SELECT count(*) FROM messages WHERE id=?", snapshot.MessageID); got != 0 {
			t.Fatal("源行仍存在")
		}
	case "read":
		status, raw, headers := readPut(f, snapshot.BotID, snapshot.BotSeq)
		receipt := assertReadReceipt(t, snapshot.BotID, status, raw, headers)
		if receipt.Read.Seq != "1" || snapshot.BotSeq != 1 {
			t.Fatalf("共享已读未到首创建消息的水位: %s", receipt.Read.Seq)
		}
	case "rotation":
		payload := strings.Replace(assembledRegistration("synthetic-rotated-opush-registration", 12, 11), `"provider":"fcm"`, `"provider":"opush"`, 1)
		status, body, headers := f.admin("PUT", assembledPushPath, payload)
		assertAssembledPush(t, status, http.StatusOK, body, headers, "")
		if got := alertCreateCount(t, observer, "SELECT count(*) FROM device_push_registrations WHERE session_id=? AND provider='opush' AND registration_version=12", snapshot.SessionID); got != 1 {
			t.Fatal("OPush 注册版本未轮换")
		}
	case "mode":
		status, body, headers := f.admin("PUT", assembledNotificationsPath, assembledNotifications(3, "none"))
		assertAssembledPush(t, status, http.StatusOK, body, headers, "")
		if got := alertCreateCount(t, observer, "SELECT count(*) FROM device_notification_settings WHERE device_id=? AND settings_version=4 AND json_extract(configuration,'$.notify_channel')='none'", snapshot.DeviceID); got != 1 {
			t.Fatal("通知设置未切换到 none")
		}
	case "revoked":
		status, body, headers := f.admin("DELETE", "/api/v1/devices/"+f.androidID+"/session", "")
		if status != http.StatusNoContent || body != "" || headers.Get("Cache-Control") != "no-store" {
			t.Fatalf("会话撤销失败: HTTP %d", status)
		}
	case "generation":
		// 模拟管理员代次推进的 SQLite 结果，不运行密码轮换流程。
		f.sql("UPDATE administrator SET auth_generation=auth_generation+1 WHERE id=1")
		if got := alertCreateCount(t, observer, "SELECT count(*) FROM administrator WHERE id=1 AND auth_generation>?", snapshot.SessionGeneration); got != 1 {
			t.Fatal("管理员身份代次未推进")
		}
	default:
		t.Fatalf("未知策略观察原因 %q", reason)
	}
}

func TestAssembledPushSourceReadBeforeClaim(t *testing.T) {
	for _, window := range []string{"queued", "backoff"} {
		for _, reason := range []string{"missing", "read", "rotation", "mode", "revoked", "generation", "expiry"} {
			t.Run(window+"/"+reason, func(t *testing.T) {
				f, observer, syncJob, alertJob := newPushSourceReadFixture(t)
				now := alertJob.Snapshot.CreatedAt.Add(time.Second)
				expiry := alertJob.Snapshot.ExpiresAt
				if reason == "expiry" {
					// 第一次 unknown 返回时有足够期限排下一次重试。
					now = expiry.Add(-10*time.Second - time.Nanosecond)
				}
				calls := 0
				worker := push.NewOPushAlertWorker(push.NewJobRepository(observer.store), func() time.Time { return now }, pushComposeTTL,
					pushComposeAlertDispatch(func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
						pushComposeAlertEnvelope(t, envelope, alertJob)
						calls++
						return push.AlertUnknownDelivery, nil
					}))
				wantAttempt := int64(0)
				if window == "backoff" {
					got, err := worker.Step(context.Background())
					if err != nil || got != (push.OPushAlertStepResult{Dispatched: true, Applied: true}) || calls != 1 {
						t.Fatalf("退避夹具未完成第一次外发: %+v, %v", got, err)
					}
					wantAttempt = 1
					next := now.Add(10 * time.Second)
					pushComposeResult(t, observer, alertJob, "queued", wantAttempt, "unknown_delivery", now, next)
					now = next.Add(-time.Nanosecond)
				}
				before := syncMergeRows(t, observer)
				if reason != "expiry" {
					changePushSourceRead(t, f, observer, alertJob.Snapshot, reason)
				}
				if !reflect.DeepEqual(before, syncMergeRows(t, observer)) {
					t.Fatal("源或共享已读变动立刻改写了 queued 待办")
				}
				business := syncAttemptBusinessState(t, observer)
				if window == "backoff" {
					got, err := worker.Step(context.Background())
					if err != nil || got != (push.OPushAlertStepResult{}) || calls != 1 ||
						!reflect.DeepEqual(before, syncMergeRows(t, observer)) {
						t.Fatalf("退避结束前出现租约、写入或派发: %+v, %v", got, err)
					}
					now = now.Add(time.Nanosecond)
				}
				if reason == "expiry" {
					now = expiry
				}
				got, err := worker.Step(context.Background())
				row := before[alertJob.Snapshot.ID]
				if len(row) != 26 || row[4] != "queued" || row[5] != wantAttempt || row[19] != nil || row[20] != nil {
					t.Fatal("检查前缺少目标 queued 状态或已有租约")
				}
				switch reason {
				case "missing", "read":
					row[4] = "suppressed"
				case "mode":
					// 设置旧快照可以被 Reserve 领取，但未通过 Begin，仍保留租约。
					leased := syncMergeRows(t, observer)[alertJob.Snapshot.ID]
					if len(leased) != 26 || leased[19] == nil || leased[20] != now.Add(pushComposeTTL).UnixNano() {
						t.Fatal("旧设置的候选没有留下预期租约")
					}
					row[4], row[19], row[20] = "leased", leased[19], now.Add(pushComposeTTL).UnixNano()
				}
				if err != nil || got != (push.OPushAlertStepResult{}) || calls != int(wantAttempt) ||
					!reflect.DeepEqual(before, syncMergeRows(t, observer)) || business != syncAttemptBusinessState(t, observer) {
					t.Fatalf("可领取后重复派发、增加尝试或改写原快照及业务: %+v, %v", got, err)
				}
				now = now.Add(pushComposeTTL + time.Nanosecond)
				if reason == "mode" {
					now = now.Add(-2 * time.Nanosecond)
				}
				got, err = worker.Step(context.Background())
				if err != nil || got != (push.OPushAlertStepResult{}) || calls != int(wantAttempt) ||
					!reflect.DeepEqual(before, syncMergeRows(t, observer)) {
					t.Fatalf("后续轮次改变已抑制或无法派发的提醒: %+v, %v", got, err)
				}
				pushComposeAssertTwoJobKeys(t, observer, syncJob, alertJob)
			})
		}
	}
}

// 只命中 Step 中 Check 成功返回后直接执行的 context 检查。仓储、数据库驱动和
// Step 的 nextNow 闭包也读取同一 Context，但都不能触发这个观察点。
type pushSourceReadBoundaryContext struct {
	context.Context
	afterCheck func()
}

func (ctx pushSourceReadBoundaryContext) Err() error {
	pc, _, _, ok := runtime.Caller(1)
	if ok && strings.HasSuffix(runtime.FuncForPC(pc).Name(), "/push.(*OPushAlertWorker).Step") {
		ctx.afterCheck()
	}
	return ctx.Context.Err()
}

func TestAssembledPushSourceReadBeforeCheckFence(t *testing.T) {
	for _, window := range []struct {
		name    string
		trigger int
		attempt int64
	}{
		{"before-begin", 2, 0},
		{"before-check", 3, 1},
	} {
		for _, reason := range []string{"rotation", "mode", "revoked", "generation", "expiry"} {
			t.Run(window.name+"/"+reason, func(t *testing.T) {
				f, observer, syncJob, alertJob := newPushSourceReadFixture(t)
				now := alertJob.Snapshot.CreatedAt.Add(time.Second)
				expiry := alertJob.Snapshot.ExpiresAt
				if reason == "expiry" {
					now = expiry.Add(-time.Nanosecond)
				}
				until := now.Add(pushComposeTTL)
				var before map[string][]any
				var business [32]byte
				clockReads := 0
				worker := push.NewOPushAlertWorker(push.NewJobRepository(observer.store), func() time.Time {
					clockReads++
					if clockReads == window.trigger {
						if reason == "expiry" {
							now = expiry
						} else {
							changePushSourceRead(t, f, observer, alertJob.Snapshot, reason)
						}
						before = syncMergeRows(t, observer)
						business = syncAttemptBusinessState(t, observer)
					}
					return now
				}, pushComposeTTL, pushComposeAlertDispatch(func(_ context.Context, _ push.OPushAlertEnvelope) (push.AlertOutcome, error) {
					t.Error("最新身份、配置或期限已不允许派发")
					return push.AlertAccepted, nil
				}))
				got, err := worker.Step(context.Background())
				row := before[alertJob.Snapshot.ID]
				if len(row) != 26 || row[4] != "leased" || row[5] != window.attempt ||
					row[19] == nil || row[20] != until.UnixNano() || row[24] != nil || row[25] != nil {
					t.Fatal("未命中预期的 Begin／Check 租约窗口")
				}
				if err != nil || got != (push.OPushAlertStepResult{}) || clockReads != window.trigger+1 ||
					!reflect.DeepEqual(before, syncMergeRows(t, observer)) || business != syncAttemptBusinessState(t, observer) {
					t.Fatalf("失效尝试不应外发或提前终止原租约: %+v, %v", got, err)
				}
				pushComposeAssertTwoJobKeys(t, observer, syncJob, alertJob)
			})
		}
	}
}

func TestAssembledPushSourceReadAfterCheck(t *testing.T) {
	for _, window := range []string{"before-adapter", "in-adapter", "before-apply", "after-apply"} {
		for _, reason := range []string{"missing", "read", "rotation", "mode", "revoked", "generation", "expiry"} {
			t.Run(window+"/"+reason, func(t *testing.T) {
				f, observer, syncJob, alertJob := newPushSourceReadFixture(t)
				start := alertJob.Snapshot.CreatedAt.Add(time.Second)
				expiry := alertJob.Snapshot.ExpiresAt
				if reason == "expiry" {
					start = expiry.Add(-time.Nanosecond)
				}
				now := start
				calls, clockReads, changes := 0, 0, 0
				var baseline map[string][]any
				var business [32]byte
				mutate := func() {
					t.Helper()
					changes++
					if reason == "expiry" {
						now = expiry
					} else {
						changePushSourceRead(t, f, observer, alertJob.Snapshot, reason)
					}
					baseline = syncMergeRows(t, observer)
					business = syncAttemptBusinessState(t, observer)
					row := baseline[alertJob.Snapshot.ID]
					if len(row) != 26 || row[5] != int64(1) {
						t.Fatal("变更没有发生在已提交 Begin 后")
					}
					if window != "after-apply" && (row[4] != "leased" || row[19] == nil || row[20] != start.Add(pushComposeTTL).UnixNano() ||
						row[21] == nil || row[22] != row[20] || row[23] != start.UnixNano() || row[24] != nil || row[25] != nil) {
						t.Fatal("变更前缺少已提交的尝试，或结果已持久化")
					}
				}
				var ctx context.Context = context.Background()
				if window == "before-adapter" {
					ctx = pushSourceReadBoundaryContext{Context: ctx, afterCheck: func() {
						if calls != 0 || clockReads != 3 || changes != 0 {
							t.Fatalf("未命中 Check 到 adapter 之间: calls=%d clock=%d changes=%d", calls, clockReads, changes)
						}
						mutate()
					}}
				}
				worker := push.NewOPushAlertWorker(push.NewJobRepository(observer.store), func() time.Time {
					clockReads++
					if window == "before-apply" && clockReads == 4 {
						if calls != 1 {
							t.Fatal("未先经过 adapter")
						}
						mutate()
					}
					return now
				}, pushComposeTTL, pushComposeAlertDispatch(func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
					pushComposeAlertEnvelope(t, envelope, alertJob)
					calls++
					if window == "in-adapter" {
						mutate()
					}
					return push.AlertAccepted, nil
				}))
				got, err := worker.Step(ctx)
				if err != nil || !got.Dispatched || calls != 1 || clockReads != 4 {
					t.Fatalf("Check 通过后未走完一次假调用: %+v, %v, calls=%d clock=%d", got, err, calls, clockReads)
				}
				wantApplied := reason == "missing" || reason == "read" || window == "after-apply"
				if got.Applied != wantApplied {
					t.Fatalf("结果持久化与原 attempt / 身份围栏不符: %+v", got)
				}
				if wantApplied {
					pushComposeResult(t, observer, alertJob, "accepted", 1, "accepted", now, alertJob.NextAttemptAt)
				}
				if window == "after-apply" {
					persisted := syncMergeRows(t, observer)
					mutate()
					if !reflect.DeepEqual(persisted, baseline) {
						t.Fatal("结果提交后的变化改写了提醒审计记录")
					}
				} else if wantApplied {
					row := baseline[alertJob.Snapshot.ID]
					row[4], row[19], row[20], row[24], row[25] = "accepted", nil, nil, "accepted", now.UnixNano()
				}
				if changes != 1 || !reflect.DeepEqual(baseline, syncMergeRows(t, observer)) ||
					business != syncAttemptBusinessState(t, observer) {
					t.Fatal("晚结果、快照或业务状态出现超范围写入")
				}
				// 旧设置版本可以在租约到期后重领，冻结行为已由 ModeCAS 组合覆盖。
				// 这里在有效租约内复查另外一轮不会改写或重复派发。
				now = start.Add(time.Nanosecond)
				got, err = worker.Step(context.Background())
				if err != nil || got != (push.OPushAlertStepResult{}) || calls != 1 ||
					!reflect.DeepEqual(baseline, syncMergeRows(t, observer)) {
					t.Fatalf("第二轮重放已处理提醒或写入旧身份结果: %+v, %v", got, err)
				}
				pushComposeAssertTwoJobKeys(t, observer, syncJob, alertJob)
			})
		}
	}
}

func TestAssembledPushSourceReadLeaseTakeover(t *testing.T) {
	f, observer, syncJob, alertJob := newPushSourceReadFixture(t)
	start := alertJob.Snapshot.CreatedAt.Add(time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), pushComposeTimeout)
	defer cancel()
	entered := make(chan push.OPushAlertEnvelope, 1)
	resume := make(chan struct{})
	type stepOutcome struct {
		result push.OPushAlertStepResult
		err    error
	}
	completed := make(chan stepOutcome, 1)
	exited := make(chan struct{})
	old := push.NewOPushAlertWorker(push.NewJobRepository(f.store), func() time.Time { return start }, pushComposeTTL,
		pushComposeAlertDispatch(func(ctx context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
			entered <- envelope
			select {
			case <-resume:
				return push.AlertTargetInvalid, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}))
	go func() {
		defer close(exited)
		got, err := old.Step(ctx)
		completed <- stepOutcome{got, err}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(pushComposeTimeout):
			t.Error("旧 Worker 未退出，无法结束夹具")
		}
	})
	select {
	case envelope := <-entered:
		pushComposeAlertEnvelope(t, envelope, alertJob)
	case done := <-completed:
		t.Fatalf("旧 Worker 未进入假 adapter: %+v, %v", done.result, done.err)
	case <-ctx.Done():
		t.Fatal("旧 Worker 未进入假 adapter", ctx.Err())
	}
	now := start.Add(pushComposeTTL - time.Nanosecond)
	calls := 0
	current := push.NewOPushAlertWorker(push.NewJobRepository(observer.store), func() time.Time { return now }, pushComposeTTL,
		pushComposeAlertDispatch(func(_ context.Context, envelope push.OPushAlertEnvelope) (push.AlertOutcome, error) {
			calls++
			pushComposeAlertEnvelope(t, envelope, alertJob)
			return push.AlertAccepted, nil
		}))
	before := syncMergeRows(t, observer)
	got, err := current.Step(ctx)
	if err != nil || got != (push.OPushAlertStepResult{}) || calls != 0 || !reflect.DeepEqual(before, syncMergeRows(t, observer)) {
		t.Fatalf("同设备租约有效时另一 Store 派发或改写: %+v, %v", got, err)
	}
	now = now.Add(time.Nanosecond)
	got, err = current.Step(ctx)
	if err != nil || got != (push.OPushAlertStepResult{Dispatched: true, Applied: true}) || calls != 1 {
		t.Fatalf("租约到期后另一 Store 未领取并完成尝试: %+v, %v", got, err)
	}
	pushComposeResult(t, observer, alertJob, "accepted", 2, "accepted", now, alertJob.NextAttemptAt)
	after := syncMergeRows(t, observer)
	close(resume)
	select {
	case done := <-completed:
		// 两个 Worker 故意看到不同时间。原票据在旧 Worker 的时钟内未过期，
		// 仍必须由已提交的新尝试及终态阻止覆盖。
		if done.err != nil || done.result != (push.OPushAlertStepResult{Dispatched: true}) ||
			!reflect.DeepEqual(after, syncMergeRows(t, observer)) {
			t.Fatalf("旧结果覆盖了另一 Store 的新尝试: %+v, %v", done.result, done.err)
		}
	case <-ctx.Done():
		t.Fatal("旧 Worker 未退出", ctx.Err())
	}
	pushComposeAssertTwoJobKeys(t, observer, syncJob, alertJob)
}
