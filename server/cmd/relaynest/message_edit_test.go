package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/bots"
	"relaynest/server/internal/health"
	"relaynest/server/internal/httpapi"
	"relaynest/server/internal/messages"
	"relaynest/server/internal/storage"
)

const (
	patchEditKey       = "994f8df5-5cdb-4445-863a-962ed8a89111"
	patchEditOtherKey  = "994f8df5-5cdb-4445-863a-962ed8a89112"
	patchEditThirdKey  = "994f8df5-5cdb-4445-863a-962ed8a89113"
	patchEditMissingID = "994f8df5-5cdb-4445-863a-962ed8a89114"
	patchEditBody      = `{"format":"markdown","text":"更新正文","expected_revision":1}`
)

func patchEdit(t *testing.T, f *botHTTPFixture, id, key, token, body string) (int, string, http.Header) {
	t.Helper()
	return f.request("PATCH", "/api/v1/bot/messages/"+id, body, "bot", token, map[string]string{"Idempotency-Key": key})
}

func createPatchEditMessage(t *testing.T, f *botHTTPFixture, b bots.Created, key string, reply *string) historyMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{"format": "plain", "text": "original-edit-body", "reply_to_message_id": reply})
	if err != nil {
		t.Fatal(err)
	}
	status, raw, h := referenceRequest(f, b, false, key, string(data))
	if status != 201 || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("创建应用消息: %d %s", status, raw)
	}
	return assertHistoryMessage(t, raw)
}

func patchEditError(t *testing.T, status int, raw string, h http.Header, wantStatus int, wantCode string) {
	t.Helper()
	var response struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &response); err != nil || status != wantStatus ||
		response.Error.Code != wantCode || response.Error.RequestID == "" ||
		h.Get("Cache-Control") != "no-store" || h.Get("Content-Type") != "application/json" ||
		strings.Contains(raw, "original-edit-body") {
		t.Fatalf("PATCH 错误响应: status=%d body=%s err=%v", status, raw, err)
	}
}

func assertPatchEditMessage(t *testing.T, status int, raw string, h http.Header) historyMessage {
	t.Helper()
	if status != 200 || h.Get("Cache-Control") != "no-store" || h.Get("Content-Type") != "application/json" {
		t.Fatalf("PATCH 回执: %d %s", status, raw)
	}
	return assertHistoryMessage(t, raw)
}

func patchEditDeliveryState(t *testing.T, f *botHTTPFixture) string {
	t.Helper()
	var state string
	err := f.store.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT json_group_array(json_array(delivery_id,event_id,payload_json,state,state_version,attempt))
			FROM (SELECT * FROM deliveries ORDER BY delivery_id)`).Scan(&state)
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAssembledMessageEditFullReplacement(t *testing.T) {
	f := uploadHTTP(t, attachments.DefaultLimits())
	// 在注册前创建原回复，确保被编辑的应用消息是本设备实际 Sync 归并的起始消息。
	original := historyCreate(t, f.botHTTPFixture, f.bot.Bot.ID, "patch-reply-original", "原始回复", nil)
	alertCreateRegister(t, f.botHTTPFixture, f.android.Token, "fcm", 7, 0)
	alertCreateRegister(t, f.botHTTPFixture, f.android.Token, "opush", 11, 0)
	// 只为已有内部推送流程提供原始双用途待办，不启用真实厂商发送。
	config := strings.Replace(assembledNotifications(0, "vendor"), `"expected_version":0,`, "", 1)
	f.sql(`INSERT INTO device_notification_settings(device_id,settings_version,updated_at,configuration) VALUES(?,3,?,?)`,
		alertCreateDevice, time.Now().UTC().Format(time.RFC3339Nano), config)

	created := createPatchEditMessage(t, f.botHTTPFixture, f.bot, patchEditKey, &original.ID)
	replacement := historyCreate(t, f.botHTTPFixture, f.bot.Bot.ID, "patch-reply-replacement", "当前回复", nil)
	file := attachmentHistoryUpload(t, f, "file", patchEditKey)
	image := attachmentHistoryUpload(t, f, "image", patchEditOtherKey)
	attachmentHistoryLink(t, f, original, file, 3)
	status, readBody, h := readPut(f.botHTTPFixture, f.bot.Bot.ID, 2)
	beforeRead := assertReadReceipt(t, f.bot.Bot.ID, status, readBody, h)
	jobs := syncMergeRows(t, f.botHTTPFixture)
	deliveries := patchEditDeliveryState(t, f.botHTTPFixture)
	syncJob, alertJob := pushComposeJobs(t, f.botHTTPFixture, created.ID)
	pushComposeAssertTwoJobKeysForEdit(t, jobs, syncJob.Snapshot.ID, alertJob.Snapshot.ID)

	link := "https://example.test/action"
	callback := " 原样保留 \n"
	buttons := [][]messages.Button{{{ID: "url", Label: "链接", URL: &link}, {ID: "call", Label: "回调", CallbackData: &callback}}}
	body, err := json.Marshal(map[string]any{
		"format": "markdown", "text": " 修改后的正文 ",
		"attachments":         []messages.AttachmentReference{{ID: strings.ToUpper(image.ID), Kind: image.Kind}, file},
		"reply_to_message_id": strings.ToUpper(replacement.ID), "buttons": buttons, "expected_revision": 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	count := func() int64 {
		return alertCreateCount(t, f.botHTTPFixture, "SELECT count(*) FROM changes WHERE entity_id=?", created.ID)
	}
	beforeChanges := count()
	status, raw, headers := patchEdit(t, f.botHTTPFixture, strings.ToUpper(created.ID), patchEditKey, f.bot.APIToken.Token, string(body))
	updated := assertPatchEditMessage(t, status, raw, headers)
	if updated.ID != created.ID || updated.BotID != created.BotID || updated.BotSeq != created.BotSeq ||
		updated.CreatedAt != created.CreatedAt || updated.Revision != 2 || updated.Sender != "application" ||
		updated.Format != "markdown" || updated.Text != " 修改后的正文 " ||
		!reflect.DeepEqual(updated.Attachments, []messages.AttachmentReference{image, file}) ||
		!reflect.DeepEqual(updated.Buttons, buttons) || !reflect.DeepEqual(updated.Reply, &replacement.ID) ||
		count() != beforeChanges+1 {
		t.Fatalf("完整编辑响应或唯一 changes 不符: %+v", updated)
	}
	detail := "/api/v1/client/messages/" + created.ID
	if got := assertHistoryMessage(t, historyGet(t, f.botHTTPFixture, detail)); !reflect.DeepEqual(got, updated) {
		t.Fatalf("历史与编辑返回不同: %+v", got)
	}
	if n := alertCreateCount(t, f.botHTTPFixture, "SELECT count(*) FROM messages WHERE id=? AND original_reply_to_message_id=?", created.ID, original.ID); n != 1 {
		t.Fatal("编辑改写了原始回复")
	}
	stale, staleBody, staleHeaders := patchEdit(t, f.botHTTPFixture, created.ID, patchEditThirdKey, f.bot.APIToken.Token, patchEditBody)
	patchEditError(t, stale, staleBody, staleHeaders, 409, "REVISION_CONFLICT")
	conflict, conflictBody, conflictHeaders := patchEdit(t, f.botHTTPFixture, created.ID, patchEditKey, f.bot.APIToken.Token, patchEditBody)
	patchEditError(t, conflict, conflictBody, conflictHeaders, 409, "IDEMPOTENCY_CONFLICT")

	status, clearedRaw, headers := patchEdit(t, f.botHTTPFixture, created.ID, patchEditOtherKey, f.bot.APIToken.Token,
		`{"format":"plain","text":"保留正文并清除其他字段","expected_revision":2}`)
	cleared := assertPatchEditMessage(t, status, clearedRaw, headers)
	if cleared.Revision != 3 || cleared.Reply != nil || len(cleared.Buttons) != 0 || len(cleared.Attachments) != 0 ||
		cleared.Attachments == nil || cleared.Buttons == nil || count() != beforeChanges+2 {
		t.Fatalf("省略字段没有清空: %+v", cleared)
	}
	status, again, headers := patchEdit(t, f.botHTTPFixture, created.ID, patchEditKey, f.bot.APIToken.Token, string(body))
	if status != 200 || headers.Get("Cache-Control") != "no-store" || again != raw || count() != beforeChanges+2 {
		t.Fatal("后续编辑没有保留旧幂等快照")
	}
	status, attachmentRaw, headers := patchEdit(t, f.botHTTPFixture, created.ID, patchEditThirdKey, f.bot.APIToken.Token,
		fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":"image"}],"reply_to_message_id":null,"expected_revision":3}`, image.ID))
	attachmentOnly := assertPatchEditMessage(t, status, attachmentRaw, headers)
	if attachmentOnly.Revision != 4 || attachmentOnly.Text != "" || attachmentOnly.Reply != nil ||
		len(attachmentOnly.Buttons) != 0 || !reflect.DeepEqual(attachmentOnly.Attachments, []messages.AttachmentReference{image}) ||
		count() != beforeChanges+3 {
		t.Fatalf("仅附件更新或显式清除回复失败: %+v", attachmentOnly)
	}
	if receipt := createPatchEditMessage(t, f.botHTTPFixture, f.bot, patchEditKey, &original.ID); !reflect.DeepEqual(receipt, created) {
		t.Fatal("编辑改写原创建回执")
	}
	old := assertHistoryMessage(t, historyGet(t, f.botHTTPFixture, "/api/v1/client/messages/"+original.ID))
	if !reflect.DeepEqual(old.Attachments, []messages.AttachmentReference{file}) || f.count("ready") != 2 ||
		!reflect.DeepEqual(jobs, syncMergeRows(t, f.botHTTPFixture)) ||
		patchEditDeliveryState(t, f.botHTTPFixture) != deliveries {
		t.Fatal("编辑改写共享附件、物理元数据或既有 Sync/Alert 待办")
	}
	status, readBody, headers = readPut(f.botHTTPFixture, f.bot.Bot.ID, 2)
	afterRead := assertReadReceipt(t, f.bot.Bot.ID, status, readBody, headers)
	if afterRead.Read != beforeRead.Read {
		t.Fatal("编辑改变共享已读版本或未读语义")
	}
}

func pushComposeAssertTwoJobKeysForEdit(t *testing.T, rows map[string][]any, ids ...string) {
	t.Helper()
	// 本夹具还创建了管理员消息，允许它们各自保有原始静默待办。
	for _, id := range ids {
		if len(rows[id]) != 26 || rows[id][4] != "queued" {
			t.Fatal("应用消息缺少原始待办")
		}
	}
}

func TestAssembledMessageEditAuthorizationAndValidation(t *testing.T) {
	f := uploadHTTP(t, attachments.DefaultLimits())
	target := createPatchEditMessage(t, f.botHTTPFixture, f.bot, patchEditKey, nil)
	admin := historyCreate(t, f.botHTTPFixture, f.bot.Bot.ID, "patch-admin", "管理员消息", nil)
	other := clientMessageBot(t, f.botHTTPFixture)
	foreign := createPatchEditMessage(t, f.botHTTPFixture, other, patchEditOtherKey, nil)
	receiver, _, err := bots.New(f.store).Create(context.Background(), bots.CreateRequest{
		Name: "receive-only", Enabled: true, Capabilities: bots.Capabilities{Receive: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	upload := attachmentHistoryUpload(t, f, "file", patchEditKey)
	f.sql(`INSERT INTO attachments(id,bot_id,kind,filename,media_type,storage_key,state,size,sha256,created_at)
		VALUES(?,?, 'file','foreign','text/plain','foreign.ready','ready',1,zeroblob(32),'2026-01-01T00:00:00Z')`,
		patchEditOtherKey, other.Bot.ID)
	f.sql(`INSERT INTO attachments(id,bot_id,kind,filename,media_type,state,created_at)
		VALUES(?,?,'file','staging','text/plain','staging','2026-01-01T00:00:00Z')`, patchEditThirdKey, f.bot.Bot.ID)
	token := f.bot.APIToken.Token
	refBody := func(id, kind string) string {
		return fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":%q}],"expected_revision":1}`, id, kind)
	}
	before := readSnapshot(t, f.botHTTPFixture)
	for _, tc := range []struct {
		name, id, key, token, body string
		status                     int
		code                       string
	}{
		{"anonymous", target.ID, patchEditKey, "", patchEditBody, 401, "UNAUTHORIZED"},
		{"android", target.ID, patchEditKey, f.android.Token, patchEditBody, 401, "UNAUTHORIZED"},
		{"webhook", target.ID, patchEditKey, f.bot.WebhookKey.Key, patchEditBody, 401, "UNAUTHORIZED"},
		{"receive-only", target.ID, patchEditKey, receiver.APIToken.Token, patchEditBody, 403, "FORBIDDEN"},
		{"foreign-target", foreign.ID, patchEditKey, token, patchEditBody, 404, "RESOURCE_NOT_FOUND"},
		{"administrator-target", admin.ID, patchEditKey, token, patchEditBody, 404, "RESOURCE_NOT_FOUND"},
		{"missing-target", patchEditMissingID, patchEditKey, token, patchEditBody, 404, "RESOURCE_NOT_FOUND"},
		{"foreign-reply", target.ID, patchEditKey, token, fmt.Sprintf(`{"format":"plain","text":"ok","expected_revision":1,"reply_to_message_id":%q}`, foreign.ID), 404, "RESOURCE_NOT_FOUND"},
		{"foreign-attachment", target.ID, patchEditKey, token, refBody(patchEditOtherKey, "file"), 404, "RESOURCE_NOT_FOUND"},
		{"not-ready", target.ID, patchEditKey, token, refBody(patchEditThirdKey, "file"), 404, "RESOURCE_NOT_FOUND"},
		{"wrong-kind", target.ID, patchEditKey, token, refBody(upload.ID, "image"), 422, "VALIDATION_FAILED"},
		{"missing-idempotency", target.ID, "", token, patchEditBody, 400, "INVALID_REQUEST"},
		{"invalid-path", "invalid", patchEditKey, token, patchEditBody, 422, "VALIDATION_FAILED"},
		{"unknown-and-case", target.ID, patchEditKey, token, `{"format":"plain","text":"ok","Expected_Revision":1}`, 400, "INVALID_REQUEST"},
		{"missing-revision", target.ID, patchEditKey, token, `{"format":"plain","text":"ok"}`, 400, "INVALID_REQUEST"},
		{"duplicate-revision", target.ID, patchEditKey, token, `{"format":"plain","text":"ok","expected_revision":1,"expected_revision":1}`, 400, "INVALID_REQUEST"},
		{"multiple-documents", target.ID, patchEditKey, token, patchEditBody + `{}`, 400, "INVALID_REQUEST"},
		{"invalid-utf8", target.ID, patchEditKey, token, `{"format":"plain","text":"` + string([]byte{255}) + `","expected_revision":1}`, 400, "INVALID_REQUEST"},
		{"null-text", target.ID, patchEditKey, token, `{"format":"plain","text":null,"expected_revision":1}`, 422, "VALIDATION_FAILED"},
		{"zero-revision", target.ID, patchEditKey, token, `{"format":"plain","text":"ok","expected_revision":0}`, 422, "VALIDATION_FAILED"},
		{"duplicate-attachment", target.ID, patchEditKey, token, fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":"file"},{"id":%q,"kind":"file"}],"expected_revision":1}`, upload.ID, strings.ToUpper(upload.ID)), 422, "VALIDATION_FAILED"},
		{"mixed-button-kinds", target.ID, patchEditKey, token, `{"format":"plain","buttons":[[{"id":"x","label":"l","url":null,"callback_data":"x"}]],"expected_revision":1}`, 422, "VALIDATION_FAILED"},
		{"body-limit", target.ID, patchEditKey, token, patchEditBody + strings.Repeat(" ", 256<<10), 413, "PAYLOAD_TOO_LARGE"},
		{"text-limit", target.ID, patchEditKey, token, fmt.Sprintf(`{"format":"plain","text":%q,"expected_revision":1}`, strings.Repeat("字", (64<<10)/3+1)), 413, "PAYLOAD_TOO_LARGE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw, h := patchEdit(t, f.botHTTPFixture, tc.id, tc.key, tc.token, tc.body)
			patchEditError(t, status, raw, h, tc.status, tc.code)
		})
	}
	if got := readSnapshot(t, f.botHTTPFixture); got != before {
		t.Fatal("拒绝请求触发了持久写入")
	}
}

func TestAssembledMessageEditFaultsAndCancellation(t *testing.T) {
	for _, tc := range []struct{ name, fault string }{
		{"sql", `CREATE TRIGGER patch_fault AFTER INSERT ON idempotency WHEN NEW.operation='editBotMessage' BEGIN SELECT RAISE(ABORT,'synthetic'); END;`},
		{"commit", `CREATE TABLE patch_parent(id PRIMARY KEY);
			CREATE TABLE patch_child(id REFERENCES patch_parent(id) DEFERRABLE INITIALLY DEFERRED);
			CREATE TRIGGER patch_fault AFTER INSERT ON idempotency WHEN NEW.operation='editBotMessage' BEGIN INSERT INTO patch_child VALUES(1); END;`},
		{"canceled", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := uploadHTTP(t, attachments.DefaultLimits())
			target := createPatchEditMessage(t, f.botHTTPFixture, f.bot, patchEditKey, nil)
			ref := attachmentHistoryUpload(t, f, "file", patchEditKey)
			body := fmt.Sprintf(`{"format":"plain","text":"更新正文","attachments":[{"id":%q,"kind":"file"}],"expected_revision":1}`, ref.ID)
			if tc.fault != "" {
				f.sql(tc.fault)
			}
			before := readSnapshot(t, f.botHTTPFixture)
			if tc.name == "canceled" {
				patchEditCancelAfterCandidate(t, f, target.ID, body)
			} else {
				status, raw, h := patchEdit(t, f.botHTTPFixture, target.ID, patchEditKey, f.bot.APIToken.Token, body)
				patchEditError(t, status, raw, h, 503, "SERVICE_UNAVAILABLE")
				if strings.Contains(raw, "patch_child") || strings.Contains(raw, "synthetic") {
					t.Fatal("公开响应泄漏原始持久错误")
				}
			}
			if got := readSnapshot(t, f.botHTTPFixture); got != before {
				t.Fatal("失败后候选消息、附件、引用、changes 或幂等记录部分持久化")
			}
			if tc.fault != "" {
				f.sql("DROP TRIGGER patch_fault")
			}
			status, raw, h := patchEdit(t, f.botHTTPFixture, target.ID, patchEditKey, f.bot.APIToken.Token, body)
			out := assertPatchEditMessage(t, status, raw, h)
			if out.Revision != 2 || !reflect.DeepEqual(out.Attachments, []messages.AttachmentReference{ref}) {
				t.Fatal("解除故障后原请求未准确提交")
			}
		})
	}
}

func patchEditCancelAfterCandidate(t *testing.T, f *uploadFixture, id, body string) {
	t.Helper()
	staged, finished := make(chan struct{}), make(chan error, 1)
	handler := *f.handler
	handler.MessageEditHandler = httpapi.NewMessageEditHandler(bots.New(f.store), messages.New(f.store),
		func(ctx context.Context, work func(*sql.Tx) error) error {
			err := f.store.Write(ctx, func(tx *sql.Tx) error {
				if err := work(tx); err != nil {
					return err
				}
				close(staged)
				<-ctx.Done()
				return ctx.Err()
			})
			finished <- err
			return err
		})
	server := httptest.NewTLSServer(httpapi.New(health.New(nil), &handler))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, _, err := patchEditRequest(ctx, server, id, patchEditKey, f.bot.APIToken.Token, body)
		done <- err
	}()
	select {
	case <-staged:
	case err := <-done:
		t.Fatalf("请求未将真实候选写入事务: %v", err)
	case <-ctx.Done():
		t.Fatal("未到达提交前取消窗口")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("客户端未观察到取消: %v", err)
	}
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("未在 SQLite 写边界观察到取消: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("服务端取消未结束")
	}
}

func patchEditRequest(ctx context.Context, server *httptest.Server, id, key, token, body string) (int, string, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, "PATCH", server.URL+"/api/v1/bot/messages/"+id, strings.NewReader(body))
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := server.Client().Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), resp.Header, err
}

func TestAssembledMessageEditCompetingStoresAndRestart(t *testing.T) {
	f := botHTTP(t, nil)
	bot := clientMessageBot(t, f)
	target := createPatchEditMessage(t, f, bot, patchEditKey, nil)
	open := func() (*httptest.Server, *storage.Store) {
		t.Helper()
		server := httptest.NewTLSServer(http.NotFoundHandler())
		store, handlers, err := authenticationDependencies(context.Background(), f.databasePath, server.URL, nil)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		server.Config.Handler = httpapi.New(health.New(nil), handlers)
		return server, store
	}
	secondServer, secondStore := open()
	defer secondStore.Close()
	defer secondServer.Close()
	type result struct {
		status   int
		raw, key string
		head     http.Header
		err      error
	}
	start, out := make(chan struct{}), make(chan result, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i, server := range []*httptest.Server{f.server, secondServer} {
		key := []string{patchEditKey, patchEditOtherKey}[i]
		go func() {
			<-start
			status, raw, h, err := patchEditRequest(ctx, server, target.ID, key, bot.APIToken.Token, patchEditBody)
			out <- result{status, raw, key, h, err}
		}()
	}
	close(start)
	first, second := <-out, <-out
	if first.status != 200 {
		first, second = second, first
	}
	if first.err != nil || second.err != nil {
		t.Fatalf("并行 HTTPS 请求失败: %v %v", first.err, second.err)
	}
	if updated := assertPatchEditMessage(t, first.status, first.raw, first.head); updated.Revision != 2 {
		t.Fatal("并行编辑不止一次提交")
	}
	patchEditError(t, second.status, second.raw, second.head, 409, "REVISION_CONFLICT")

	issued, _, err := bots.New(f.store).RotateAPIToken(context.Background(), bot.Bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.server.Close()
	secondServer.Close()
	if err := secondStore.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, restartedStore := open()
	defer restartedStore.Close()
	defer restarted.Close()
	status, raw, h, err := patchEditRequest(ctx, restarted, target.ID, first.key, bot.APIToken.Token, patchEditBody)
	if err != nil {
		t.Fatal(err)
	}
	patchEditError(t, status, raw, h, 401, "UNAUTHORIZED")
	status, raw, h, err = patchEditRequest(ctx, restarted, target.ID, first.key, issued.Token, patchEditBody)
	if err != nil || raw != first.raw {
		t.Fatalf("真实重启后新凭据未恢复原始回执: %v %s", err, raw)
	}
	assertPatchEditMessage(t, status, raw, h)
}

func TestAssembledMessageEditRevisionRepresentations(t *testing.T) {
	f := botHTTP(t, nil)
	bot := clientMessageBot(t, f)
	target := createPatchEditMessage(t, f, bot, patchEditKey, nil)
	submit := func(key, revision string) (int, string, http.Header) {
		t.Helper()
		return patchEdit(t, f, target.ID, key, bot.APIToken.Token,
			fmt.Sprintf(`{"format":"plain","text":"整数版本","expected_revision":%s}`, revision))
	}

	status, receipt, headers := submit(patchEditKey, "10e-1")
	if edited := assertPatchEditMessage(t, status, receipt, headers); edited.Revision != 2 {
		t.Fatalf("等值版本未准确更新: %d", edited.Revision)
	}
	committed := readSnapshot(t, f)
	for _, value := range []string{
		"1", "1.0000", "0.01e2", "0.001E+0003", "1e+" + strings.Repeat("0", 2048),
		"1" + strings.Repeat("0", 2048) + "e-2048",
	} {
		status, body, headers := submit(patchEditKey, value)
		assertPatchEditMessage(t, status, body, headers)
		if body != receipt || readSnapshot(t, f) != committed {
			t.Fatal("同键等值版本改变了回执或已提交状态")
		}
	}

	for _, tc := range []struct {
		name, value, code string
		status            int
	}{
		{"fraction", "1.0000000000000000001", "INVALID_REQUEST", 400},
		{"fraction-after-shift", "10e-2", "INVALID_REQUEST", 400},
		{"overflow", "9.223372036854775808e18", "INVALID_REQUEST", 400},
		{"negative-overflow", "-9223372036854775809.0", "INVALID_REQUEST", 400},
		{"huge-positive-exponent", "1e2147483647", "INVALID_REQUEST", 400},
		{"huge-negative-exponent", "1e-2147483648", "INVALID_REQUEST", 400},
		{"long-exponent", "1e" + strings.Repeat("9", 8192), "INVALID_REQUEST", 400},
		{"quoted", `"1.0"`, "INVALID_REQUEST", 400},
		{"boolean", "true", "INVALID_REQUEST", 400},
		{"null", "null", "VALIDATION_FAILED", 422},
		{"zero", "-0.000e" + strings.Repeat("9", 4096), "VALIDATION_FAILED", 422},
		{"negative-in-range", "-9.223372036854775808e18", "VALIDATION_FAILED", 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body, headers := submit(patchEditOtherKey, tc.value)
			patchEditError(t, status, body, headers, tc.status, tc.code)
			if readSnapshot(t, f) != committed {
				t.Fatal("拒绝非法版本后持久状态改变")
			}
		})
	}

	// 大于浮点安全范围的相邻 revision 仍须精确区分。
	f.sql("UPDATE messages SET revision=? WHERE id=?", int64(9223372036854775806), target.ID)
	before := readSnapshot(t, f)
	status, body, headers := submit(patchEditThirdKey, "9.223372036854775805e18")
	patchEditError(t, status, body, headers, 409, "REVISION_CONFLICT")
	if readSnapshot(t, f) != before {
		t.Fatal("相邻旧版本改写了持久状态")
	}
	status, receipt, headers = submit(patchEditThirdKey, "9.223372036854775806e18")
	if edited := assertPatchEditMessage(t, status, receipt, headers); edited.Revision != 9223372036854775807 {
		t.Fatalf("高精度版本未准确更新: %d", edited.Revision)
	}
	committed = readSnapshot(t, f)
	status, body, headers = submit(patchEditThirdKey, "9223372036854775806.00")
	assertPatchEditMessage(t, status, body, headers)
	if body != receipt || readSnapshot(t, f) != committed {
		t.Fatal("高精度同键等值版本改变了回执或已提交状态")
	}
}
