package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"relaynest/server/internal/auth"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/messages"
)

const callbackData = " /confirm <&> 原样\n😀 "

func callbackSetup(t *testing.T) (*botHTTPFixture, bots.Created, string) {
	t.Helper()
	f := botHTTP(t, nil)
	b := clientMessageBot(t, f)
	m := createPatchEditMessage(t, f, b, patchEditKey, nil)
	body := fmt.Sprintf(`{"format":"plain","expected_revision":1,"buttons":[[{"id":"go","label":"确认","callback_data":%q},{"id":"link","label":"链接","url":"https://example.test"}]]}`, callbackData)
	status, raw, h := patchEdit(t, f, m.ID, patchEditKey, b.APIToken.Token, body)
	assertPatchEditMessage(t, status, raw, h)
	return f, b, fmt.Sprintf(`{"message_id":%q,"message_revision":2,"button_id":"go"}`, m.ID)
}

func callbackPath(bot string) string { return "/api/v1/client/bots/" + bot + "/callbacks" }

func callbackSuccess(t *testing.T, f *botHTTPFixture, bot, key, body, token string) messages.CallbackReceipt {
	t.Helper()
	status, raw, h := f.request("POST", callbackPath(bot), body, "android", token, map[string]string{"Idempotency-Key": key})
	var receipt messages.CallbackReceipt
	var fields map[string]json.RawMessage
	if status != 201 || h.Get("Cache-Control") != "no-store" || h.Get("Content-Type") != "application/json" ||
		json.Unmarshal([]byte(raw), &fields) != nil || len(fields) != 7 || fields["callback_data"] == nil ||
		json.Unmarshal([]byte(raw), &receipt) != nil || !idempotency.ValidKey(receipt.EventID) || !idempotency.ValidKey(receipt.DeliveryID) || receipt.CreatedAt.IsZero() {
		t.Fatalf("回调回执错误，状态码 %d", status)
	}
	return receipt
}

func callbackFailure(t *testing.T, f *botHTTPFixture, bot, body, kind, token string, headers map[string]string, want int, code string) {
	t.Helper()
	before := readSnapshot(t, f)
	status, raw, h := f.request("POST", callbackPath(bot), body, kind, token, headers)
	var response struct {
		Error struct {
			Code      string
			RequestID string `json:"request_id"`
		}
	}
	if status != want || h.Get("Cache-Control") != "no-store" || json.Unmarshal([]byte(raw), &response) != nil ||
		response.Error.Code != code || response.Error.RequestID == "" || strings.Contains(raw, "callback_data") || strings.Contains(raw, "event_id") || strings.Contains(raw, "/confirm") || strings.Contains(raw, "fault") || before != readSnapshot(t, f) {
		t.Fatalf("错误响应或回滚不符，预期 %d %s，得到 %d %s", want, code, status, response.Error.Code)
	}
}

func TestAssembledCallbackReplayAndEdit(t *testing.T) {
	f, b, body := callbackSetup(t)
	id := b.Bot.ID
	first := callbackSuccess(t, f, id, patchEditKey, body, f.android.Token)
	if !idempotency.ValidKey(first.MessageID) || first.CallbackData != callbackData || first.ButtonID != "go" || first.MessageRevision != 2 || !strings.Contains(body, first.MessageID) {
		t.Fatal("点击快照不符")
	}
	a, err := auth.ReadAdministrator(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := f.sessions.Create(context.Background(), a.AuthGeneration, auth.SessionInput{ClientType: "android", DeviceID: "00000000-0000-4000-8000-000000000002", DeviceName: "另一设备"})
	if err != nil {
		t.Fatal(err)
	}
	again := callbackSuccess(t, f, id, patchEditOtherKey, body, second.Token)
	if again.EventID == first.EventID || again.DeliveryID == first.DeliveryID || again.CallbackData != callbackData {
		t.Fatal("新键未产生独立点击")
	}
	status, raw, h := patchEdit(t, f, first.MessageID, patchEditOtherKey, b.APIToken.Token, `{"format":"plain","expected_revision":2,"buttons":[[{"id":"go","label":"新按钮","callback_data":""}]]}`)
	assertPatchEditMessage(t, status, raw, h)
	for _, revision := range []string{"2.0", "20e-1", "0.02E+2"} {
		retry := strings.Replace(body, `"message_revision":2`, `"message_revision":`+revision, 1)
		if got := callbackSuccess(t, f, strings.ToUpper(id), patchEditKey, strings.Replace(retry, first.MessageID, strings.ToUpper(first.MessageID), 1), second.Token); got != first {
			t.Fatal("编辑后跨设备等值重试未恢复原回执")
		}
	}
	changed := strings.Replace(body, `"message_revision":2`, `"message_revision":3`, 1)
	callbackFailure(t, f, id, changed, "android", f.android.Token, map[string]string{"Idempotency-Key": patchEditKey}, 409, "IDEMPOTENCY_CONFLICT")
	callbackFailure(t, f, id, body, "android", f.android.Token, map[string]string{"Idempotency-Key": patchEditThirdKey}, 409, "BUTTON_STALE")
	updated := callbackSuccess(t, f, id, patchEditThirdKey, changed, f.android.Token)
	if updated.CallbackData != "" || updated.MessageRevision != 3 {
		t.Fatal("编辑后新点击快照有误")
	}
	if alertCreateCount(t, f, "SELECT count(*) FROM messages") != 1 || alertCreateCount(t, f, "SELECT count(*) FROM interaction_events") != 3 || alertCreateCount(t, f, "SELECT count(*) FROM deliveries") != 3 || alertCreateCount(t, f, "SELECT count(*) FROM changes WHERE type='delivery.upsert'") != 3 {
		t.Fatal("回调产生聊天消息或投递计数错误")
	}
	for i, r := range []messages.CallbackReceipt{first, again} {
		if alertCreateCount(t, f, `SELECT count(*) FROM deliveries d JOIN interaction_events e ON e.event_id=d.event_id
 WHERE d.delivery_id=? AND e.event_id=? AND e.callback_data=? AND e.device_id=?
 AND json_extract(d.payload_json,'$.device_id')=e.device_id AND json_extract(d.payload_json,'$.administrator_id')=e.administrator_id
 AND json_extract(d.payload_json,'$.callback_data')=e.callback_data AND json_extract(d.payload_json,'$.type')='button.callback'`, r.DeliveryID, r.EventID, callbackData, fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)) != 1 {
			t.Fatal("历史投递的来源或点击参数被改写")
		}
	}
}

func TestAssembledCallbackValidation(t *testing.T) {
	f, b, body := callbackSetup(t)
	headers := map[string]string{"Idempotency-Key": patchEditKey}
	fail := func(raw string, status int, code string) {
		t.Helper()
		callbackFailure(t, f, b.Bot.ID, raw, "android", f.android.Token, headers, status, code)
	}
	for _, raw := range []string{"{}", body + "{}", strings.Replace(body, "button_id", "Button_ID", 1), strings.Replace(body, `"go"`, "123", 1), strings.Replace(body, "go", "\xff", 1), strings.Replace(body, "go", `\ud800`, 1)} {
		fail(raw, 400, "INVALID_REQUEST")
	}
	for _, field := range []string{"callback_data", "administrator_id", "session_id", "device_id", `button_\u0069d`} {
		fail(strings.TrimSuffix(body, "}")+`,"`+field+`":"go"}`, 400, "INVALID_REQUEST")
	}
	for _, value := range []string{`"2"`, "2.00000000000000000001", "2e99999999", "9223372036854775808", "true"} {
		fail(strings.Replace(body, `"message_revision":2`, `"message_revision":`+value, 1), 400, "INVALID_REQUEST")
	}
	for _, value := range []string{"-1", "0", "null"} {
		fail(strings.Replace(body, `"message_revision":2`, `"message_revision":`+value, 1), 422, "VALIDATION_FAILED")
	}
	fail(strings.Replace(body, "go", "", 1), 422, "VALIDATION_FAILED")
	fail(strings.Repeat(" ", 262145-len(body))+body, 413, "PAYLOAD_TOO_LARGE")
	for _, button := range []string{"missing", "link", `\ud83d\ude00`, `\\ud800`} {
		fail(strings.Replace(body, "go", button, 1), 409, "BUTTON_STALE")
	}
	for _, bad := range []map[string]string{nil, {"Idempotency-Key": "bad"}, {"Content-Type": "text/plain", "Idempotency-Key": patchEditKey}} {
		callbackFailure(t, f, b.Bot.ID, body, "android", f.android.Token, bad, 400, "INVALID_REQUEST")
	}
	callbackSuccess(t, f, b.Bot.ID, patchEditKey, strings.Repeat(" ", 262144-len(body))+body, f.android.Token)
}

func TestAssembledCallbackHeaders(t *testing.T) {
	f, b, body := callbackSetup(t)
	before := readSnapshot(t, f)
	for _, tc := range []struct {
		instance, keys []string
		code           string
	}{
		{nil, []string{patchEditKey}, "INSTANCE_REQUIRED"},
		{[]string{f.instanceID, f.instanceID}, []string{patchEditKey}, "INVALID_REQUEST"},
		{[]string{f.instanceID}, []string{patchEditKey, patchEditKey}, "INVALID_REQUEST"},
	} {
		req, err := http.NewRequest("POST", f.server.URL+callbackPath(b.Bot.ID), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.android.Token)
		for _, id := range tc.instance {
			req.Header.Add("X-RelayNest-Instance-ID", id)
		}
		for _, key := range tc.keys {
			req.Header.Add("Idempotency-Key", key)
		}
		resp, err := f.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ Error struct{ Code string } }
		err = json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 400 || result.Error.Code != tc.code || resp.Header.Get("Cache-Control") != "no-store" || before != readSnapshot(t, f) {
			t.Fatalf("缺失或重复头处理错误 %d %s", resp.StatusCode, result.Error.Code)
		}
	}
}

func TestAssembledCallbackAuthorization(t *testing.T) {
	f, b, body := callbackSetup(t)
	id := b.Bot.ID
	key := map[string]string{"Idempotency-Key": patchEditKey}
	other, _, err := bots.New(f.store).Create(context.Background(), bots.CreateRequest{Name: "other", Enabled: true, Capabilities: bots.Capabilities{Send: true, Receive: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{other.Bot.ID, patchEditMissingID} {
		callbackFailure(t, f, target, body, "android", f.android.Token, key, 404, "RESOURCE_NOT_FOUND")
	}
	callbackSuccess(t, f, id, patchEditKey, body, f.android.Token)
	for _, cred := range []struct{ kind, token string }{{"web", f.web.Token}, {"android", f.web.Token}, {"android", b.APIToken.Token}, {"android", b.WebhookKey.Key}, {"android", ""}} {
		callbackFailure(t, f, id, body, cred.kind, cred.token, key, 401, "AUTHENTICATION_REQUIRED")
	}
	for _, tc := range []struct {
		name, value string
		status      int
		code        string
	}{
		{"X-RelayNest-Instance-ID", "bad", 400, "INVALID_REQUEST"},
		{"X-RelayNest-Instance-ID", patchEditMissingID, 409, "INSTANCE_MISMATCH"},
		{"Cookie", "relaynest_session=" + f.web.Token, 401, "AUTHENTICATION_REQUIRED"},
	} {
		callbackFailure(t, f, id, body, "android", f.android.Token, map[string]string{"Idempotency-Key": patchEditKey, tc.name: tc.value}, tc.status, tc.code)
	}
	f.sql("UPDATE bots SET enabled=0 WHERE id=?", id)
	callbackFailure(t, f, id, body, "android", f.android.Token, key, 409, "BOT_DISABLED")
	f.sql("UPDATE bots SET enabled=1,can_receive=0 WHERE id=?", id)
	callbackFailure(t, f, id, body, "android", f.android.Token, key, 403, "FORBIDDEN")
	f.sql("UPDATE bots SET can_receive=1 WHERE id=?", id)
	f.sql("UPDATE administrator SET auth_generation=auth_generation+1")
	callbackFailure(t, f, id, body, "android", f.android.Token, key, 401, "AUTHENTICATION_REQUIRED")
}

func TestAssembledCallbackRollback(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		status    int
		code      string
	}{
		{"generation", `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN UPDATE administrator SET auth_generation=auth_generation+1;END`, 401, "AUTHENTICATION_REQUIRED"},
		{"disabled", `CREATE TRIGGER fault AFTER INSERT ON deliveries BEGIN UPDATE bots SET enabled=0;END`, 409, "BOT_DISABLED"},
		{"renew", `CREATE TRIGGER fault BEFORE UPDATE OF idle_expires_at ON sessions BEGIN SELECT RAISE(ABORT,'fault');END`, 503, "SERVICE_UNAVAILABLE"},
		{"commit", `CREATE TABLE deferred_check(id REFERENCES bots(id) DEFERRABLE INITIALLY DEFERRED);CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN INSERT INTO deferred_check VALUES('missing');END`, 503, "SERVICE_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, b, body := callbackSetup(t)
			f.sql(tc.sql)
			callbackFailure(t, f, b.Bot.ID, body, "android", f.android.Token, map[string]string{"Idempotency-Key": patchEditKey}, tc.status, tc.code)
			f.sql("DROP TRIGGER fault")
			callbackSuccess(t, f, b.Bot.ID, patchEditKey, body, f.android.Token)
		})
	}
}
