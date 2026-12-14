package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/messages"
)

func TestAssembledCreateAttachments(t *testing.T) {
	f := uploadHTTP(t, attachments.DefaultLimits())
	file := attachmentHistoryUpload(t, f, "file", patchEditKey)
	image := attachmentHistoryUpload(t, f, "image", patchEditOtherKey)
	original := historyCreate(t, f.botHTTPFixture, f.bot.Bot.ID, "create-attachment-source", "source", nil)
	alertCreateRegister(t, f.botHTTPFixture, f.android.Token, "fcm", 7, 0)
	alertCreateRegister(t, f.botHTTPFixture, f.android.Token, "opush", 11, 0)
	config := strings.Replace(assembledNotifications(0, "vendor"), `"expected_version":0,`, "", 1)
	f.sql(`INSERT INTO device_notification_settings(device_id,settings_version,updated_at,configuration) VALUES(?,3,?,?)`, alertCreateDevice, time.Now().UTC().Format(time.RFC3339Nano), config)
	refs := []messages.AttachmentReference{file, image}
	payload, err := json.Marshal(map[string]any{"format": "markdown", "attachments": refs, "reply_to_message_id": original.ID})
	if err != nil {
		t.Fatal(err)
	}
	body := string(payload)
	headers := map[string]string{"Idempotency-Key": patchEditKey, "X-RelayNest-Instance-ID": "bad"}
	const route = "/api/v1/bot/messages"
	before := attachmentHistorySnapshot(t, f)
	status, raw, h := f.request("POST", route, body, "bot", f.android.Token, headers)
	patchEditError(t, status, raw, h, 401, "UNAUTHORIZED")
	status, raw, h = f.request("POST", "/api/v1/client/bots/"+f.bot.Bot.ID+"/messages", body, "android", f.android.Token, headers)
	patchEditError(t, status, raw, h, 400, "INVALID_REQUEST")
	status, raw, h = referenceRequest(f.botHTTPFixture, f.bot, true, patchEditKey, body)
	patchEditError(t, status, raw, h, 422, "VALIDATION_FAILED")
	f.sql(`CREATE TRIGGER create_fault AFTER INSERT ON idempotency BEGIN SELECT RAISE(ABORT,'private-path');END`)
	status, raw, h = referenceRequest(f.botHTTPFixture, f.bot, false, patchEditKey, body)
	patchEditError(t, status, raw, h, 503, "SERVICE_UNAVAILABLE")
	if strings.Contains(raw, "private-path") || attachmentHistorySnapshot(t, f) != before {
		t.Fatal("失败泄漏或部分提交")
	}
	f.sql("DROP TRIGGER create_fault")
	status, first, h := f.request("POST", route, body, "bot", f.bot.APIToken.Token, headers)
	if status != 201 || h.Get("Cache-Control") != "no-store" || strings.Contains(first, "private-") {
		t.Fatal(status, first)
	}
	m := assertHistoryMessage(t, first)
	if m.Sender != "application" || m.Revision != 1 || m.Text != "" || m.Reply == nil || *m.Reply != original.ID || !reflect.DeepEqual(m.Attachments, refs) {
		t.Fatal("首版附件或引用错误")
	}
	if got := assertHistoryMessage(t, historyGet(t, f.botHTTPFixture, "/api/v1/client/messages/"+m.ID)); !reflect.DeepEqual(got, m) {
		t.Fatal("历史与创建回执不一致")
	}
	pushComposeJobs(t, f.botHTTPFixture, m.ID)
	status, raw, h = patchEdit(t, f.botHTTPFixture, m.ID, patchEditKey, f.bot.APIToken.Token, patchEditBody)
	if len(assertPatchEditMessage(t, status, raw, h).Attachments) != 0 {
		t.Fatal("编辑未清除附件")
	}
	before = attachmentHistorySnapshot(t, f)
	status, raw, h = referenceRequest(f.botHTTPFixture, f.bot, false, patchEditKey, body)
	if status != 201 || h.Get("Cache-Control") != "no-store" || first != raw || before != attachmentHistorySnapshot(t, f) {
		t.Fatal("重放未保留首版或重复创建待办", status)
	}
}
