package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAssembledAlertCreateSQLFaultsAndRecovery(t *testing.T) {
	const dropFault = "DROP TRIGGER alert_create_fault"
	cases := []struct {
		name, fault, repair string
	}{
		{
			name:   "sync-read",
			fault:  "ALTER TABLE device_notification_settings RENAME TO alert_create_hidden_settings",
			repair: "ALTER TABLE alert_create_hidden_settings RENAME TO device_notification_settings",
		},
		{
			name: "sync-insert-after-first-target",
			fault: `CREATE TRIGGER alert_create_fault BEFORE INSERT ON push_jobs WHEN NEW.purpose='sync'
 AND EXISTS (SELECT 1 FROM push_jobs WHERE purpose='sync' AND message_id=NEW.message_id)
 BEGIN SELECT RAISE(ABORT,'synthetic sync insert fault'); END`,
			repair: dropFault,
		},
		{
			name: "sync-merge-after-first-target",
			fault: `CREATE TRIGGER alert_create_fault BEFORE UPDATE OF target_change_seq ON push_jobs WHEN NEW.purpose='sync'
 AND EXISTS (SELECT 1 FROM push_jobs WHERE purpose='sync' AND target_change_seq=NEW.target_change_seq)
 BEGIN SELECT RAISE(ABORT,'synthetic sync merge fault'); END`,
			repair: dropFault,
		},
		{
			name:   "alert-read",
			fault:  "ALTER TABLE bot_read_states RENAME TO alert_create_hidden_read_states",
			repair: "ALTER TABLE alert_create_hidden_read_states RENAME TO bot_read_states",
		},
		{
			name: "alert-insert-abort-after-first-target",
			fault: `CREATE TRIGGER alert_create_fault BEFORE INSERT ON push_jobs WHEN NEW.purpose='alert'
 AND EXISTS (SELECT 1 FROM push_jobs WHERE purpose='alert' AND message_id=NEW.message_id)
 BEGIN SELECT RAISE(ABORT,'synthetic alert insert fault'); END`,
			repair: dropFault,
		},
		{
			name: "alert-insert-ignore-after-first-target",
			fault: `CREATE TRIGGER alert_create_fault BEFORE INSERT ON push_jobs WHEN NEW.purpose='alert'
 AND EXISTS (SELECT 1 FROM push_jobs WHERE purpose='alert' AND message_id=NEW.message_id)
 BEGIN SELECT RAISE(IGNORE); END`,
			repair: dropFault,
		},
		{
			name: "receipt-insert",
			fault: `CREATE TRIGGER alert_create_fault AFTER INSERT ON idempotency WHEN NEW.operation='createBotMessage'
 BEGIN SELECT RAISE(ABORT,'synthetic receipt fault'); END`,
			repair: dropFault,
		},
		{
			name: "deferred-foreign-key-at-commit",
			fault: `CREATE TABLE alert_create_parent(id TEXT PRIMARY KEY);
CREATE TABLE alert_create_child(
 message_id TEXT PRIMARY KEY,
 parent_id TEXT NOT NULL REFERENCES alert_create_parent(id) DEFERRABLE INITIALLY DEFERRED
);
CREATE TRIGGER alert_create_fault AFTER INSERT ON idempotency WHEN NEW.operation='createBotMessage'
BEGIN INSERT INTO alert_create_child VALUES(NEW.message_id,'synthetic deferred parent'); END`,
			// 阳性对照只补父行，保留原触发器，再次走完整的 INSERT 和 COMMIT。
			repair: "INSERT INTO alert_create_parent VALUES('synthetic deferred parent')",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := botHTTP(t, nil)
			bot := clientMessageBot(t, f)
			_, _, secondAccess := alertCreateTargets(t, f)
			alertCreateGuardOrder(f, 2, 2)
			status, raw, h := syncCreateRequest(f, bot, false, clientMessageKey)
			initial := syncCreateReceipt(t, status, raw, h, false)
			if len(syncMergeRows(t, f)) != 4 {
				t.Fatal("故障前缺少已提交的 Sync 和 Alert")
			}
			wantSyncs := int64(2)
			if tc.name == "sync-insert-after-first-target" {
				// 新注册版本迫使两个 Sync 都插入，同时保留原版本的已提交任务。
				alertCreateRegister(t, f, f.android.Token, "fcm", 17, 7)
				alertCreateRegister(t, f, secondAccess, "fcm", 18, 8)
				wantSyncs = 4
			}
			f.sql(tc.fault)
			before := alertCreateDBState(t, f)
			lastChange := alertCreateCount(t, f, `SELECT seq FROM sqlite_sequence WHERE name='changes'`)
			status, raw, h = syncCreateRequest(f, bot, false, alertCreateNextKey)
			envelope := assertAssembledPush(t, status, http.StatusServiceUnavailable, raw, h, "SERVICE_UNAVAILABLE")
			var message, requestID string
			if json.Unmarshal(envelope["message"], &message) != nil || message != http.StatusText(http.StatusServiceUnavailable) ||
				json.Unmarshal(envelope["request_id"], &requestID) != nil || requestID == "" ||
				string(envelope["retryable"]) != "true" || strings.Contains(raw, "synthetic") {
				t.Fatal("故障响应泄露内部信息或丢失重试语义")
			}
			if after := alertCreateDBState(t, f); before != after {
				t.Fatal("失败后数据库、序号或已提交任务发生变化")
			}

			f.sql(tc.repair)
			status, receipt, h := syncCreateRequest(f, bot, false, alertCreateNextKey)
			recovered := syncCreateReceipt(t, status, receipt, h, false)
			if initial.BotSeq != "1" || recovered.BotSeq != "2" ||
				alertCreateCount(t, f, `SELECT count(*) FROM messages WHERE bot_id=?`, bot.Bot.ID) != 2 ||
				alertCreateCount(t, f, `SELECT seq FROM sqlite_sequence WHERE name='changes'`) != lastChange+1 ||
				alertCreateCount(t, f, `SELECT count(*) FROM changes WHERE change_seq=? AND entity_id=?`, lastChange+1, recovered.ID) != 1 ||
				alertCreateCount(t, f, `SELECT count(*) FROM idempotency WHERE operation='createBotMessage' AND key=? AND message_id=?`, alertCreateNextKey, recovered.ID) != 1 ||
				alertCreateCount(t, f, `SELECT count(*) FROM push_jobs WHERE purpose='sync'`) != wantSyncs ||
				alertCreateCount(t, f, `SELECT count(*) FROM push_jobs WHERE purpose='sync' AND target_change_seq=?`, lastChange+1) != 2 ||
				alertCreateCount(t, f, `SELECT count(*) FROM push_jobs WHERE purpose='alert'`) != 4 ||
				alertCreateCount(t, f, `SELECT count(*) FROM push_jobs WHERE purpose='alert' AND message_id=? AND target_change_seq=?`, recovered.ID, lastChange+1) != 2 {
				t.Fatal("撤除故障后原键没有恰好提交一次")
			}
			if tc.name == "deferred-foreign-key-at-commit" &&
				alertCreateCount(t, f, `SELECT count(*) FROM alert_create_child JOIN alert_create_parent ON parent_id=id WHERE message_id=?`, recovered.ID) != 1 {
				t.Fatal("延迟外键合法阳性对照没有提交")
			}
			after := alertCreateDBState(t, f)
			status, replay, h := syncCreateRequest(f, bot, false, alertCreateNextKey)
			syncCreateReceipt(t, status, replay, h, false)
			if replay != receipt || alertCreateDBState(t, f) != after {
				t.Fatal("恢复后的重放修改数据或回执")
			}
		})
	}
}
