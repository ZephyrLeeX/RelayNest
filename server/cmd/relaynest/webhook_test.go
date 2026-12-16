package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/messages"
)

func webhookReject(t *testing.T, f *botHTTPFixture, path, secret, body string, headers map[string]string, want int, code string) {
	t.Helper()
	before := alertCreateDBState(t, f)
	status, raw, h := f.request("POST", path, body, "bot", secret, headers)
	assertBotResponse(t, status, want, raw, h)
	var response struct{ Error struct{ Code string } }
	if json.Unmarshal([]byte(raw), &response) != nil || response.Error.Code != code ||
		strings.Contains(raw, "private-") || secret != "" && strings.Contains(raw, secret) {
		t.Fatal("Webhook 错误码异常或响应泄漏")
	}
	if before != alertCreateDBState(t, f) {
		t.Fatal("Webhook 拒绝请求后数据库有变化")
	}
}

func TestWebhookCreateAndReplay(t *testing.T) {
	d := downloadHTTP(t)
	f, bot := d.botHTTPFixture, d.bot
	parent := referenceSource(t, f, bot)
	path := "/api/v1/webhooks/" + bot.Bot.ID
	// 同一幂等键可在 Bot API 和 Webhook 两种操作中独立使用。
	headers := map[string]string{"Idempotency-Key": clientMessageKey, "X-RelayNest-Instance-ID": "ignored"}
	link, data := "https://example.invalid/help", "private-callback"
	buttons := [][]messages.Button{{{ID: "help", Label: "帮助", URL: &link}, {ID: "ok", Label: "确认", CallbackData: &data}}}
	refs := []messages.AttachmentReference{{ID: d.id, Kind: "file"}}
	payload, err := json.Marshal(messages.CreateRequest{Format: "markdown", Text: "private-text", Attachments: refs, ReplyToMessageID: &parent, Buttons: buttons})
	if err != nil {
		t.Fatal(err)
	}
	body := string(payload)
	before := referenceCounters(t, f)
	status, first, h := f.request("POST", path, body, "bot", bot.WebhookKey.Key, headers)
	assertBotResponse(t, status, 201, first, h)
	m := assertHistoryMessage(t, first)
	if m.ID == parent || m.BotID != bot.Bot.ID || m.Sender != "application" || m.Revision != 1 || m.Text != "private-text" || m.Reply == nil || *m.Reply != parent ||
		!reflect.DeepEqual(m.Buttons, buttons) || !reflect.DeepEqual(m.Attachments, refs) {
		t.Fatal("Webhook 首版消息不完整")
	}
	referenceAssertDelta(t, before, referenceCounters(t, f), []int64{1, 1, 0, 0, 1, 0, 1, 1})
	if got := assertHistoryMessage(t, historyGet(t, f, "/api/v1/client/messages/"+m.ID)); !reflect.DeepEqual(m, got) {
		t.Fatal("Webhook 回执与已持久化消息不一致")
	}
	unchanged := alertCreateDBState(t, f)
	status, raw, h := patchEdit(t, f, m.ID, patchEditKey, bot.WebhookKey.Key, patchEditBody)
	patchEditError(t, status, raw, h, 401, "UNAUTHORIZED")
	postClaim(t.Context(), f.server, bot.WebhookKey.Key, claimNow).checkError(t, 401, "AUTHENTICATION_REQUIRED")
	d.get(bot.WebhookKey.Key, nil, 401, "AUTHENTICATION_REQUIRED")
	status, raw, h = d.send(bot.WebhookKey.Key, patchEditKey, "private-upload")
	assertBotResponse(t, status, 401, raw, h)
	if unchanged != alertCreateDBState(t, f) {
		t.Fatal("仅发送密钥越权写入")
	}
	status, raw, h = patchEdit(t, f, m.ID, patchEditKey, bot.APIToken.Token, patchEditBody)
	assertPatchEditMessage(t, status, raw, h)
	rotated, _, err := bots.New(f.store).RotateWebhookKey(t.Context(), bot.Bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	webhookReject(t, f, path, bot.WebhookKey.Key, body, headers, 401, "UNAUTHORIZED")
	webhookReject(t, f, path, rotated.Key, strings.Replace(body, data, "changed", 1), headers, 409, "IDEMPOTENCY_CONFLICT")
	unchanged = alertCreateDBState(t, f)
	status, raw, h = f.request("POST", path, body, "bot", rotated.Key, headers)
	assertBotResponse(t, status, 201, raw, h)
	if raw != first || unchanged != alertCreateDBState(t, f) {
		t.Fatal("密钥轮换后未原样重放首版回执")
	}
	f.sql("UPDATE bots SET can_receive=0 WHERE id=?", bot.Bot.ID)
	webhookReject(t, f, path, rotated.Key, body, headers, 403, "FORBIDDEN")
	f.sql("UPDATE bots SET can_receive=1,can_send=0 WHERE id=?", bot.Bot.ID)
	webhookReject(t, f, path, rotated.Key, body, headers, 403, "FORBIDDEN")
	f.sql("UPDATE bots SET can_send=1,enabled=0 WHERE id=?", bot.Bot.ID)
	webhookReject(t, f, path, rotated.Key, body, headers, 403, "FORBIDDEN")
	webhookReject(t, f, path, rotated.Key, clientMessageBody, map[string]string{"Idempotency-Key": referenceKey}, 403, "FORBIDDEN")
}

func TestWebhookIsolationAndRollback(t *testing.T) {
	d := downloadHTTP(t)
	f, bot := d.botHTTPFixture, d.bot
	other := clientMessageBot(t, f)
	path := "/api/v1/webhooks/" + other.Bot.ID
	headers := map[string]string{"Idempotency-Key": clientMessageKey}
	for _, secret := range []string{"", f.android.Token, f.web.Token, bot.WebhookKey.Key, other.APIToken.Token} {
		webhookReject(t, f, path, secret, clientMessageBody, headers, 401, "UNAUTHORIZED")
	}
	webhookReject(t, f, path+"?key="+other.WebhookKey.Key, "", clientMessageBody, headers, 401, "UNAUTHORIZED")
	webhookReject(t, f, path, other.WebhookKey.Key, referenceBody(referenceSource(t, f, bot)), headers, 404, "RESOURCE_NOT_FOUND")
	file := fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":"file"}]}`, d.id)
	webhookReject(t, f, path, other.WebhookKey.Key, file, headers, 404, "RESOURCE_NOT_FOUND")
	webhookReject(t, f, "/api/v1/webhooks/"+bot.Bot.ID, bot.WebhookKey.Key, strings.Replace(file, "file", "image", 1), headers, 422, "VALIDATION_FAILED")
	f.sql(`CREATE TRIGGER webhook_failure AFTER INSERT ON idempotency BEGIN SELECT RAISE(ABORT,'private-failure');END`)
	webhookReject(t, f, path, other.WebhookKey.Key, clientMessageBody, headers, 503, "SERVICE_UNAVAILABLE")
}

func TestWebhookStrictJSON(t *testing.T) {
	f := botHTTP(t, nil)
	bot := clientMessageBot(t, f)
	path, secret := "/api/v1/webhooks/"+bot.Bot.ID, bot.WebhookKey.Key
	headers := map[string]string{"Idempotency-Key": clientMessageKey}
	for _, invalid := range []map[string]string{nil, {"Idempotency-Key": "bad"}, {"Idempotency-Key": clientMessageKey, "Content-Type": "text/plain"}} {
		webhookReject(t, f, path, secret, clientMessageBody, invalid, 400, "INVALID_REQUEST")
	}
	for _, body := range []string{
		`{"format":"plain","text":"x","script":"private-script"}`,
		`{"format":"plain","text":"x","te\u0078t":"y"}`,
		`{"format":"plain","Text":"x"}`,
		`{"format":"plain","text":12}`,
		`{"format":"plain","buttons":[[{"id":"a","label":"b","url":false}]]}`,
		`{"format":"plain","buttons":[[{"id":"a","label":"b","callback_data":"x","callback_data":"y"}]]}`,
		`{"format":"plain","attachments":[{"id":"a","kind":"file","extra":true}]}`,
		clientMessageBody + "{}", `{"format":"plain","text":"` + string([]byte{0xff}) + `"}`,
	} {
		webhookReject(t, f, path, secret, body, headers, 400, "INVALID_REQUEST")
	}
	for _, body := range []string{
		`{"format":"plain"}`, `{"format":"plain","text":"a","buttons":null}`,
		`{"format":"plain","buttons":[[{"id":"a","label":"b","url":null,"callback_data":"x"}]]}`,
		`{"format":"plain","buttons":[[{"id":"a","label":"b","callback_data":"` + strings.Repeat("x", 4097) + `"}]]}`,
	} {
		webhookReject(t, f, path, secret, body, headers, 422, "VALIDATION_FAILED")
	}
	for _, body := range []string{clientMessageBody + strings.Repeat(" ", 256<<10), `{"format":"plain","text":"` + strings.Repeat("x", 65537) + `"}`} {
		webhookReject(t, f, path, secret, body, headers, 413, "PAYLOAD_TOO_LARGE")
	}
}

func TestWebhookUnicodeEscapes(t *testing.T) {
	headers := map[string]string{"Idempotency-Key": clientMessageKey}
	const payload = `{"format":"plain","text":"%s","buttons":[[{"id":"a","label":"b","callback_data":"%s"}]]}`
	for name, body := range map[string]string{
		"highText":     fmt.Sprintf(payload, `\uD800`, "x"),
		"lowText":      fmt.Sprintf(payload, `\udfff`, "x"),
		"highCallback": fmt.Sprintf(payload, "x", `\ud800`),
		"lowCallback":  fmt.Sprintf(payload, "x", `\uDFFF`),
		"truncated":    `{"format":"plain","text":"\uD8`,
	} {
		t.Run(name, func(t *testing.T) {
			f := botHTTP(t, nil)
			bot := clientMessageBot(t, f)
			path := "/api/v1/webhooks/" + bot.Bot.ID
			webhookReject(t, f, path, bot.WebhookKey.Key, body, headers, 400, "INVALID_REQUEST")
		})
	}
	f := botHTTP(t, nil)
	bot := clientMessageBot(t, f)
	path := "/api/v1/webhooks/" + bot.Bot.ID
	const escaped = `\ud83d\uDE00\\ud800�`
	const want = "😀\\ud800\uFFFD"
	status, raw, h := f.request("POST", path, fmt.Sprintf(payload, escaped, escaped), "bot", bot.WebhookKey.Key, headers)
	assertBotResponse(t, status, 201, raw, h)
	m := assertHistoryMessage(t, raw)
	if m.Text != want || len(m.Buttons) != 1 || len(m.Buttons[0]) != 1 || m.Buttons[0][0].CallbackData == nil || *m.Buttons[0][0].CallbackData != want {
		t.Fatal("合法代理对、字面反斜杠或替换字符未原样保留")
	}
}

func TestWebhookBotID(t *testing.T) {
	f := botHTTP(t, nil)
	bot, other := clientMessageBot(t, f), clientMessageBot(t, f)
	const prefix = "/api/v1/webhooks/"
	headers := map[string]string{"Idempotency-Key": clientMessageKey}
	for name, id := range map[string]string{
		"version": "00000000-0000-5000-8000-000000000000",
		"variant": "00000000-0000-4000-7000-000000000000",
		"invalid": "bad",
	} {
		t.Run(name, func(t *testing.T) {
			webhookReject(t, f, prefix+id, bot.WebhookKey.Key, clientMessageBody, headers, 404, "RESOURCE_NOT_FOUND")
		})
	}
	upper := prefix + strings.ToUpper(bot.Bot.ID)
	status, first, h := f.request("POST", upper, clientMessageBody, "bot", bot.WebhookKey.Key, headers)
	assertBotResponse(t, status, 201, first, h)
	if assertHistoryMessage(t, first).BotID != bot.Bot.ID {
		t.Fatal("大写路径未命中原 Bot")
	}
	webhookReject(t, f, upper, other.WebhookKey.Key, clientMessageBody, headers, 401, "UNAUTHORIZED")
	before := alertCreateDBState(t, f)
	status, replay, h := f.request("POST", prefix+bot.Bot.ID, clientMessageBody, "bot", bot.WebhookKey.Key, headers)
	assertBotResponse(t, status, 201, replay, h)
	if replay != first || before != alertCreateDBState(t, f) {
		t.Fatal("同一 Bot 的大小写路径未重放同一回执")
	}
}
