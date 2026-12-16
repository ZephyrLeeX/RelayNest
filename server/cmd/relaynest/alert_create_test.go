package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/auth"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/push"
)

const (
	alertCreateDevice  = "00000000-0000-4000-8000-000000000001"
	alertCreateNextKey = "00000000-0000-4000-8000-000000000811"
)

func alertCreateRegister(t *testing.T, f *botHTTPFixture, access, provider string, version, expected int64) {
	t.Helper()
	body := strings.Replace(assembledRegistration("synthetic-alert-registration", version, expected), `"provider":"fcm"`, `"provider":"`+provider+`"`, 1)
	status, raw, h := f.request("PUT", assembledPushPath, body, "android", access, nil)
	assertAssembledPush(t, status, http.StatusOK, raw, h, "")
}

func alertCreateSession(t *testing.T, f *botHTTPFixture, device string) (auth.Session, string) {
	t.Helper()
	session, secrets, err := f.sessions.Create(context.Background(), 1, auth.SessionInput{ClientType: "android", DeviceID: device, DeviceName: "alert fixture"})
	if err != nil {
		t.Fatal(err)
	}
	return session, secrets.Token
}

func alertCreateTargets(t *testing.T, f *botHTTPFixture) (first, second string, secondAccess string) {
	t.Helper()
	secondSession, secondAccess := alertCreateSession(t, f, alertCreateDevice)
	alertCreateRegister(t, f, f.android.Token, "fcm", 7, 0)
	alertCreateRegister(t, f, f.android.Token, "opush", 11, 0)
	alertCreateRegister(t, f, secondAccess, "fcm", 8, 0)
	alertCreateRegister(t, f, secondAccess, "opush", 12, 0)
	// 只向测试库写入已有 vendor 配置，生产 HTTP 仍使用原 readiness。
	config := strings.Replace(assembledNotifications(0, "vendor"), `"expected_version":0,`, "", 1)
	f.sql(`INSERT INTO device_notification_settings(device_id,settings_version,updated_at,configuration) VALUES(?,3,?,?)`,
		alertCreateDevice, time.Now().UTC().Format(time.RFC3339Nano), config)
	return f.androidID, secondSession.ID, secondAccess
}

// 用同一读事务比较全部表的行值，包含凭据摘要、序号及故障辅助表。失败时仅报告状态变化。
func alertCreateDBState(t *testing.T, f *botHTTPFixture) [32]byte {
	t.Helper()
	ctx := context.Background()
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	err := f.store.Read(ctx, func(tx *sql.Tx) error {
		tables, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' ORDER BY name`)
		if err != nil {
			return err
		}
		defer tables.Close()
		for tables.Next() {
			var table string
			if err := tables.Scan(&table); err != nil {
				return err
			}
			rows, err := tx.QueryContext(ctx, `SELECT * FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`)
			if err != nil {
				return err
			}
			columns, err := rows.Columns()
			if err != nil {
				rows.Close()
				return err
			}
			values, dest := make([]any, len(columns)), make([]any, len(columns))
			for i := range dest {
				dest[i] = &values[i]
			}
			var encoded []string
			for rows.Next() {
				if err := rows.Scan(dest...); err != nil {
					rows.Close()
					return err
				}
				raw, err := json.Marshal(values)
				if err != nil {
					rows.Close()
					return err
				}
				encoded = append(encoded, string(raw))
			}
			if err := rows.Err(); err != nil {
				return err
			}
			slices.Sort(encoded)
			if err := encoder.Encode([]any{table, encoded}); err != nil {
				return err
			}
		}
		return tables.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return [32]byte(hash.Sum(nil))
}

func alertCreateCount(t *testing.T, f *botHTTPFixture, query string, args ...any) int64 {
	t.Helper()
	var count int64
	err := f.store.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(query, args...).Scan(&count)
	})
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func alertCreateGuardOrder(f *botHTTPFixture, syncCount, alertCount int) {
	// 当前 Alert 插入前，原消息与变化须可见，且对应会话的 Sync 已写入最新水位。
	f.sql(fmt.Sprintf(`
CREATE TRIGGER alert_create_job_order BEFORE INSERT ON push_jobs WHEN NEW.purpose='alert'
BEGIN
 SELECT CASE WHEN NOT EXISTS (
  SELECT 1 FROM messages m JOIN changes c ON c.change_seq=m.created_change_seq
  WHERE m.id=NEW.message_id AND m.sender='application' AND m.bot_id=NEW.bot_id AND m.bot_seq=NEW.bot_seq
  AND c.entity_id=m.id AND c.bot_id=m.bot_id AND c.change_seq=NEW.target_change_seq
 ) OR NOT EXISTS (
  SELECT 1 FROM push_jobs WHERE purpose='sync' AND session_id=NEW.session_id AND target_change_seq=NEW.target_change_seq
 ) OR (SELECT count(*) FROM push_jobs WHERE purpose='sync' AND target_change_seq=NEW.target_change_seq)<>%d
 OR EXISTS (SELECT 1 FROM idempotency WHERE message_id=NEW.message_id)
 THEN RAISE(ABORT,'synthetic alert ordering failure') END;
END;
CREATE TRIGGER alert_create_receipt_order BEFORE INSERT ON idempotency WHEN NEW.operation='createBotMessage'
BEGIN
 SELECT CASE WHEN (
  SELECT count(*) FROM push_jobs WHERE purpose='sync'
  AND target_change_seq=(SELECT created_change_seq FROM messages WHERE id=NEW.message_id)
 )<>%d OR (
  SELECT count(*) FROM push_jobs WHERE purpose='alert' AND message_id=NEW.message_id
 )<>%d THEN RAISE(ABORT,'synthetic receipt ordering failure') END;
END`, syncCount, syncCount, alertCount))
}

func alertCreateCheckJob(t *testing.T, f *botHTTPFixture, job push.Job, message historyMessage, watermark int64, device, purpose, provider string, registration, settings int64) {
	t.Helper()
	created, err := time.Parse(time.RFC3339Nano, message.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	s := job.Snapshot
	if s.MessageID != message.ID || s.BotID != message.BotID || fmt.Sprint(s.BotSeq) != message.BotSeq ||
		s.TargetChangeSeq != watermark || s.DeploymentID != f.instanceID || s.DeviceID != device ||
		s.SessionGeneration != 1 || s.RegistrationVersion != registration || s.SettingsVersion != settings ||
		s.Purpose != purpose || s.Provider != provider || s.AlertEligible != (purpose == "alert") ||
		!s.CreatedAt.Equal(created) || !s.ExpiresAt.Equal(created.Add(24*time.Hour)) ||
		job.State != "queued" || job.Attempt != 0 || !job.NextAttemptAt.Equal(created) {
		t.Fatalf("消息 %s 的 %s 快照不符 %+v", message.ID, purpose, job)
	}
}

func TestAssembledAlertCreateSnapshotsAndReplay(t *testing.T) {
	f := botHTTP(t, nil)
	bot := clientMessageBot(t, f)
	first, second, _ := alertCreateTargets(t, f)
	// 同安装的第三会话只有 FCM；默认偏好和关闭提醒的其他会话均注册了 OPush。
	noOPush, noOPushAccess := alertCreateSession(t, f, alertCreateDevice)
	alertCreateRegister(t, f, noOPushAccess, "fcm", 9, 0)
	_, defaultAccess := alertCreateSession(t, f, "00000000-0000-4000-8000-000000000002")
	alertCreateRegister(t, f, defaultAccess, "opush", 13, 0)
	disabled, disabledAccess := alertCreateSession(t, f, "00000000-0000-4000-8000-000000000003")
	alertCreateRegister(t, f, disabledAccess, "opush", 14, 0)
	f.sql(`INSERT INTO device_notification_settings(device_id,settings_version,updated_at,configuration)
 SELECT ?,settings_version,updated_at,json_set(configuration,'$.enabled',json('false'))
 FROM device_notification_settings WHERE device_id=?`, disabled.DeviceID, alertCreateDevice)
	expired, expiredAccess := alertCreateSession(t, f, alertCreateDevice)
	alertCreateRegister(t, f, expiredAccess, "opush", 15, 0)
	f.sql(`UPDATE sessions SET idle_expires_at=1 WHERE id=?`, expired.ID)

	alertCreateGuardOrder(f, 3, 2)
	scopes := map[string]struct{ fcm, opush int64 }{first: {7, 11}, second: {8, 12}, noOPush.ID: {9, 0}}
	var previous map[string][]any
	for i, key := range []string{clientMessageKey, alertCreateNextKey} {
		status, receipt, h := syncCreateRequest(f, bot, false, key)
		message := syncCreateReceipt(t, status, receipt, h, false)
		if message.BotID != bot.Bot.ID || message.BotSeq != fmt.Sprint(i+1) || message.Sender != "application" {
			t.Fatal("Bot API 创建回执错误")
		}
		watermark := alertCreateCount(t, f, `SELECT created_change_seq FROM messages WHERE id=?`, message.ID)
		jobs := syncCreateJobs(t, f)
		if len(jobs) != 5+2*i {
			t.Fatalf("已有任务数 %d", len(jobs))
		}
		wantSync, wantAlert := map[string]bool{}, map[string]bool{}
		for _, job := range jobs {
			s := job.Snapshot
			target, ok := scopes[s.SessionID]
			if !ok {
				t.Fatal("选中未合资格的会话")
			}
			switch {
			case s.Purpose == "sync":
				if s.TargetChangeSeq != watermark || wantSync[s.SessionID] {
					t.Fatal("Sync 未合并至本次水位")
				}
				wantSync[s.SessionID] = true
				if i == 0 {
					alertCreateCheckJob(t, f, job, message, watermark, alertCreateDevice, "sync", "fcm", target.fcm, 3)
				}
			case s.MessageID == message.ID:
				if target.opush == 0 || wantAlert[s.SessionID] {
					t.Fatal("错误的 Alert 资格或重复快照")
				}
				wantAlert[s.SessionID] = true
				alertCreateCheckJob(t, f, job, message, watermark, alertCreateDevice, "alert", "opush", target.opush, 3)
			}
		}
		if len(wantSync) != 3 || len(wantAlert) != 2 {
			t.Fatal("缺少 Sync 或 Alert 快照")
		}
		rows := syncMergeRows(t, f)
		for id, original := range previous {
			if original[7] == "sync" {
				original[3] = watermark
			}
			if !reflect.DeepEqual(original, rows[id]) {
				t.Fatalf("后续创建覆盖原任务 %s", id)
			}
		}
		previous = rows
		if i == 1 {
			// 轮换 Bot 凭据、设备注册及设置后，重放仍只返回当前键的原回执。
			rotated, _, err := bots.New(f.store).RotateAPIToken(context.Background(), bot.Bot.ID)
			if err != nil {
				t.Fatal(err)
			}
			alertCreateRegister(t, f, f.android.Token, "opush", 16, 11)
			f.sql(`UPDATE device_notification_settings SET settings_version=4 WHERE device_id=?`, alertCreateDevice)
			before := alertCreateDBState(t, f)
			status, raw, h := syncCreateRequest(f, bot, false, key)
			assertAssembledPush(t, status, http.StatusUnauthorized, raw, h, "UNAUTHORIZED")
			bot.APIToken = rotated
			status, raw, h = syncCreateRequest(f, bot, false, key)
			syncCreateReceipt(t, status, raw, h, false)
			if raw != receipt {
				t.Fatal("轮换后重放没有返回原回执")
			}
			status, raw, h = f.request("POST", "/api/v1/bot/messages", `{"format":"plain","text":"冲突内容"}`, "android", rotated.Token, map[string]string{"Idempotency-Key": key})
			assertAssembledPush(t, status, http.StatusConflict, raw, h, "IDEMPOTENCY_CONFLICT")
			if after := alertCreateDBState(t, f); before != after {
				t.Fatal("凭据拒绝、重放或冲突改变数据库")
			}
		}
	}
}

func TestAssembledAlertCreateAdminAndWebhook(t *testing.T) {
	f := botHTTP(t, nil)
	bot := clientMessageBot(t, f)
	alertCreateTargets(t, f)
	status, raw, h := syncCreateRequest(f, bot, true, clientMessageKey)
	message := syncCreateReceipt(t, status, raw, h, true)
	jobs := syncCreateJobs(t, f)
	if message.Sender != "administrator" || len(jobs) != 2 {
		t.Fatal("管理员创建未保留两个 Sync 目标")
	}
	for _, job := range jobs {
		if job.Snapshot.Purpose != "sync" || job.Snapshot.MessageID != message.ID {
			t.Fatal("管理员创建出现非 Sync 任务")
		}
	}
	before := alertCreateDBState(t, f)
	headers := map[string]string{"Idempotency-Key": clientMessageKey}
	status, raw, h = f.request("POST", "/api/v1/bot/messages", clientMessageBody, "android", bot.WebhookKey.Key, headers)
	assertBotResponse(t, status, http.StatusUnauthorized, raw, h)
	path := "/api/v1/webhooks/" + bot.Bot.ID
	status, raw, h = f.request("POST", path, clientMessageBody, "bot", bot.APIToken.Token, headers)
	assertBotResponse(t, status, http.StatusUnauthorized, raw, h)
	if alertCreateDBState(t, f) != before {
		t.Fatal("混用凭据写入数据库")
	}
	status, raw, h = f.request("POST", path, clientMessageBody, "bot", bot.WebhookKey.Key, headers)
	assertBotResponse(t, status, http.StatusCreated, raw, h)
	if assertHistoryMessage(t, raw).Sender != "application" || !reflect.DeepEqual(syncCreateJobs(t, f), jobs) {
		t.Fatal("Webhook 消息身份异常或改变了推送任务")
	}
}
