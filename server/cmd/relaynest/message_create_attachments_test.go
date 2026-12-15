package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/delivery"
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
	status, raw, h = referenceRequest(f.botHTTPFixture, f.bot, true, patchEditKey, strings.Replace(body, `"file"`, `"image"`, 1))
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

func TestAssembledAdministratorCreateAttachments(t *testing.T) {
	f := uploadHTTP(t, attachments.DefaultLimits())
	file := attachmentHistoryUpload(t, f, "file", patchEditKey)
	image := attachmentHistoryUpload(t, f, "image", patchEditOtherKey)
	refs := []messages.AttachmentReference{image, file}
	payload, err := json.Marshal(map[string]any{"format": "plain", "attachments": refs})
	if err != nil {
		t.Fatal(err)
	}
	body := string(payload)
	send := func(key, body string) (int, string, http.Header) {
		return clientMessageRequest(f.botHTTPFixture, f.bot.Bot.ID, key, body)
	}
	foreign := clientMessageBot(t, f.botHTTPFixture)
	status, raw, h := clientMessageRequest(f.botHTTPFixture, foreign.Bot.ID, referenceKey, body)
	patchEditError(t, status, raw, h, 404, "RESOURCE_NOT_FOUND")
	f.sql("CREATE TRIGGER admin_fault BEFORE INSERT ON delivery_attachments BEGIN SELECT RAISE(IGNORE); END")
	state := attachmentHistorySnapshot(t, f)
	status, raw, h = send(referenceKey, body)
	patchEditError(t, status, raw, h, 503, "SERVICE_UNAVAILABLE")
	if state != attachmentHistorySnapshot(t, f) {
		t.Fatal("保护关系漏写未回滚")
	}
	f.sql("DROP TRIGGER admin_fault")
	status, first, h := send(referenceKey, strings.Replace(body, file.ID, strings.ToUpper(file.ID), 1))
	assertBotResponse(t, status, 201, first, h)
	var receipt struct {
		Message    json.RawMessage
		DeliveryID string `json:"delivery_id"`
	}
	if err := json.Unmarshal([]byte(first), &receipt); err != nil || receipt.DeliveryID == "" || strings.Contains(first, "private-") {
		t.Fatal("管理员回执错误", err)
	}
	m := assertHistoryMessage(t, string(receipt.Message))
	if m.Sender != "administrator" || m.Text != "" || m.Revision != 1 || !reflect.DeepEqual(m.Attachments, refs) {
		t.Fatal("仅附件消息首版错误")
	}
	if got := assertHistoryMessage(t, historyGet(t, f.botHTTPFixture, "/api/v1/client/messages/"+m.ID)); !reflect.DeepEqual(m, got) {
		t.Fatal("历史与回执不一致")
	}
	status, raw, h = patchEdit(t, f.botHTTPFixture, m.ID, patchEditKey, f.bot.APIToken.Token, patchEditBody)
	patchEditError(t, status, raw, h, 404, "RESOURCE_NOT_FOUND")

	// 通过正式领取事务取出事件；公开领取 HTTP 路由另行验收。
	ctx := t.Context()
	identity, err := bots.New(f.store).Authenticate(ctx, f.bot.Bot.ID, bots.APIToken, f.bot.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	var claims []delivery.Claimed
	if err := f.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		claims, err = delivery.ClaimPendingTx(ctx, tx, identity, "consumer", 2, time.Now())
		return err
	}); err != nil || len(claims) != 1 {
		t.Fatal("领取失败", err)
	}
	claim := claims[0]
	want := `{"type":"message.created","message":` + string(receipt.Message) + `}`
	if claim.DeliveryID != receipt.DeliveryID || string(claim.Event) != want {
		t.Fatal("投递快照与首版回执不一致")
	}
	// 文件核对标记失踪后，重放不能重读附件或重新排队。
	f.sql("UPDATE attachments SET state='missing' WHERE id=?", file.ID)
	// 成功重放会续期会话，只比较业务状态；失败请求同时检查会话。
	prior := clientMessageState(t, f.store)
	status, raw, h = send(referenceKey, body)
	assertBotResponse(t, status, 201, raw, h)
	if first != raw || prior != clientMessageState(t, f.store) {
		t.Fatal("重放未保留首版")
	}
	before := attachmentHistorySnapshot(t, f)
	status, raw, h = send(patchEditKey, body)
	patchEditError(t, status, raw, h, 404, "RESOURCE_NOT_FOUND")
	reversed, err := json.Marshal(map[string]any{"format": "plain", "attachments": []messages.AttachmentReference{file, image}})
	if err != nil {
		t.Fatal(err)
	}
	status, raw, h = send(referenceKey, string(reversed))
	patchEditError(t, status, raw, h, 409, "IDEMPOTENCY_CONFLICT")
	if before != attachmentHistorySnapshot(t, f) {
		t.Fatal("失败改变数据库")
	}
	var protected int
	if err := f.store.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM deliveries d JOIN delivery_attachments a ON d.event_id=a.event_id
 WHERE d.event_id=? AND d.state='leased' AND d.payload_json=? AND a.attachment_id IN (?,?)`, claim.EventID, want, file.ID, image.ID).Scan(&protected)
	}); err != nil || protected != 2 {
		t.Fatal("领取后快照或保护关系改变", err)
	}
	f.sql("UPDATE bots SET can_receive=0 WHERE id=?", f.bot.Bot.ID)
	status, raw, h = send(referenceKey, body)
	patchEditError(t, status, raw, h, 403, "FORBIDDEN")
	f.sql("UPDATE sessions SET revoked=1 WHERE client_type='android'")
	status, raw, h = send(referenceKey, body)
	patchEditError(t, status, raw, h, 401, "AUTHENTICATION_REQUIRED")
}
