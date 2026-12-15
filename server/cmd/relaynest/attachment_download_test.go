package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/attachments"
)

const downloadBytes = "12345678"

type downloadFixture struct {
	*uploadFixture
	id, key, route, tag string
}

func downloadHTTP(t *testing.T) *downloadFixture {
	t.Helper()
	return uploadForDownload(t, uploadHTTP(t, attachments.DefaultLimits()))
}
func uploadForDownload(t *testing.T, f *uploadFixture) *downloadFixture {
	t.Helper()
	status, raw, h := f.send(f.bot.APIToken.Token, uploadKey, downloadBytes)
	assertBotResponse(t, status, 201, raw, h)
	var out struct{ ID string }
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	d := &downloadFixture{uploadFixture: f, id: out.ID, route: "/api/v1/attachments/" + out.ID, tag: fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(downloadBytes)))}
	if err := f.store.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT storage_key FROM attachments WHERE id=?", out.ID).Scan(&d.key)
	}); err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *downloadFixture) get(token string, headers map[string]string, want int, expected string) http.Header {
	f.t.Helper()
	status, raw, h := f.request("GET", f.route, "", "android", token, headers)
	if status != want || h.Get("Cache-Control") != "no-store" || strings.Contains(raw, f.key) || strings.Contains(fmt.Sprint(h), f.key) || strings.Contains(raw, f.directory) {
		f.t.Fatalf("下载状态 %d，预期 %d", status, want)
	}
	if want >= 400 {
		if !strings.HasPrefix(h.Get("Content-Type"), "application/json") || !strings.Contains(raw, expected) || h.Get("ETag") != "" || h.Get("Content-Disposition") != "" || want != 416 && h.Get("Content-Range") != "" || strings.Contains(raw, downloadBytes) {
			f.t.Fatalf("异常下载响应 %d", status)
		}
		return h
	}
	if h.Get("ETag") != f.tag || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Accept-Ranges") != "bytes" || raw != expected {
		f.t.Fatalf("下载校验失败 %d", status)
	}
	if want != 304 {
		media, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if err != nil || media != "attachment" || params["filename"] != "秘密.txt" || h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Length") != strconv.Itoa(len(raw)) {
			f.t.Fatal("响应头错误", err)
		}
	}
	return h
}

func TestAttachmentDownloadHTTPPathAliases(t *testing.T) {
	f := downloadHTTP(t)
	f.server.Client().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, method := range []string{"GET", "HEAD"} {
		for _, route := range []string{
			"/api/v1/%61ttachments/./" + f.id,
			"/api//v1/attachments/" + f.id,
			"/tmp/../%61pi/%761/attachments/" + f.id,
			"/api/v1/%61ttachments/../instance-other",
			"/api//v1/attachments/",
			f.route + "/",
		} {
			status, raw, h := f.admin(method, route+"?private=opaque", "")
			if status != 400 || h.Get("Cache-Control") != "no-store" || h.Get("Location") != "" ||
				!strings.HasPrefix(h.Get("Content-Type"), "application/json") ||
				strings.Contains(fmt.Sprint(h)+raw, "opaque") ||
				method == "GET" && (!json.Valid([]byte(raw)) || !strings.Contains(raw, "INVALID_REQUEST")) ||
				method == "HEAD" && raw != "" {
				t.Errorf("%s %s 状态 %d，缓存 %q，重定向回显 %t，正文回显 %t", method, route, status,
					h.Get("Cache-Control"), strings.Contains(h.Get("Location"), "opaque"), strings.Contains(raw, "opaque"))
			}
		}
	}
	// 编码斜杠属于段内数据，不能把其他路径识别为下载路由。
	status, _, h := f.admin("GET", "/api%2Fv1/attachments/./"+f.id, "")
	if status != http.StatusTemporaryRedirect || h.Get("Location") == "" {
		t.Fatalf("编码斜杠改变了原路由行为 %d", status)
	}
	f.get(f.android.Token, nil, 200, downloadBytes)
}

func TestAttachmentDownloadHTTPConditions(t *testing.T) {
	f := downloadHTTP(t)
	token := f.android.Token
	h := f.get(token, nil, 200, downloadBytes)
	if h.Get("Last-Modified") == "" {
		t.Fatal("缺少日期")
	}
	for _, validator := range []string{f.tag, h.Get("Last-Modified")} {
		if got := f.get(token, map[string]string{"Range": "bytes=6-100", "If-Range": validator}, 206, "78").Get("Content-Range"); got != "bytes 6-7/8" {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{"W/" + f.tag, `"stale"`, "Sat, 01 Jan 2000 00:00:00 GMT"} {
		f.get(token, map[string]string{"Range": "bytes=0-1", "If-Range": bad}, 200, downloadBytes)
	}
	for _, tag := range []string{"*", f.tag, `"a,b", W/` + f.tag} {
		f.get(token, map[string]string{"Range": "broken", "If-None-Match": tag}, 304, "")
	}
	f.get(token, map[string]string{"Range": "bytes=90-,-2"}, 206, "78")
	f.get(token, map[string]string{"Range": "bytes=4-2"}, 400, "INVALID_REQUEST")
	if got := f.get(token, map[string]string{"Range": "bytes=8-,-0"}, 416, "RANGE_NOT_SATISFIABLE").Get("Content-Range"); got != "bytes */8" {
		t.Fatal(got)
	}
	status, raw, h := f.request("GET", f.route, "", "android", token, map[string]string{"Range": "bytes=0-1, 4-5, 80-"})
	media, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || status != 206 || media != "multipart/byteranges" || h.Get("Content-Range") != "" || h.Get("Content-Length") != strconv.Itoa(len(raw)) || h.Get("ETag") != f.tag {
		t.Fatal("多区间头错误", err)
	}
	mr := multipart.NewReader(strings.NewReader(raw), params["boundary"])
	for i, want := range []string{"12", "56"} {
		p, err := mr.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(p)
		if err != nil || string(body) != want || p.Header.Get("Content-Type") != "application/octet-stream" || p.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/8", 4*i, 4*i+1) {
			t.Fatal("区间错误", err)
		}
	}
	if _, err := mr.NextPart(); err != io.EOF {
		t.Fatal(err)
	}
}

func TestAttachmentDownloadHTTPAuthorization(t *testing.T) {
	f := downloadHTTP(t)
	token := f.bot.APIToken.Token
	bad := map[string]string{"Range": "broken", "If-None-Match": f.tag, "X-RelayNest-Instance-ID": "bad"}
	f.get(token, bad, 404, "RESOURCE_NOT_FOUND")
	f.get(f.android.Token, bad, 400, "INVALID_REQUEST")
	f.get(f.android.Token, map[string]string{"X-RelayNest-Instance-ID": uploadKey}, 409, "INSTANCE_MISMATCH")
	f.get(f.bot.WebhookKey.Key, nil, 401, "AUTHENTICATION_REQUIRED")
	f.get(token, map[string]string{"Cookie": "relaynest_session=" + f.web.Token}, 401, "AUTHENTICATION_REQUIRED")
	f.get("", map[string]string{"Cookie": "relaynest_session=" + f.web.Token}, 401, "AUTHENTICATION_REQUIRED")
	body := fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":"file"}]}`, f.id)
	status, raw, h := referenceRequest(f.botHTTPFixture, f.bot, false, patchEditKey, body)
	assertBotResponse(t, status, 201, raw, h)
	m := assertHistoryMessage(t, raw)
	f.get(token, map[string]string{"X-RelayNest-Instance-ID": "bad"}, 200, downloadBytes)
	other := clientMessageBot(t, f.botHTTPFixture)
	f.get(other.APIToken.Token, bad, 404, "RESOURCE_NOT_FOUND")
	status, raw, h = patchEdit(t, f.botHTTPFixture, m.ID, patchEditKey, token, fmt.Sprintf(`{"format":"plain","expected_revision":1,"attachments":[{"id":%q,"kind":"file"}],"buttons":[[{"id":"go","label":"确认","callback_data":"ok"}]]}`, f.id))
	assertPatchEditMessage(t, status, raw, h)
	cb := callbackSuccess(t, f.botHTTPFixture, f.bot.Bot.ID, patchEditKey, fmt.Sprintf(`{"message_id":%q,"message_revision":2,"button_id":"go"}`, m.ID), f.android.Token)
	status, raw, h = patchEdit(t, f.botHTTPFixture, m.ID, patchEditOtherKey, token, `{"format":"plain","expected_revision":2,"text":"edited"}`)
	assertPatchEditMessage(t, status, raw, h)
	items := postClaim(t.Context(), f.server, token, claimNow).items(t)
	if len(items) != 1 || items[0].EventID != cb.EventID {
		t.Fatal("未领取回调")
	}
	f.get(token, bad, 404, "RESOURCE_NOT_FOUND")
	f.sql("UPDATE bots SET can_send=0 WHERE id=?", f.bot.Bot.ID)
	body = fmt.Sprintf(`{"format":"plain","attachments":[{"id":%q,"kind":"file"}]}`, f.id)
	status, raw, h = referenceRequest(f.botHTTPFixture, f.bot, true, patchEditOtherKey, body)
	assertBotResponse(t, status, 201, raw, h)
	f.get(token, bad, 404, "RESOURCE_NOT_FOUND")
	items = postClaim(t.Context(), f.server, token, claimNow).items(t)
	if len(items) != 1 {
		t.Fatal("普通事件领取失败")
	}
	f.get(token, nil, 200, downloadBytes)
	f.sql("UPDATE deliveries SET lease_credential_generation=lease_credential_generation+1 WHERE event_id=?", items[0].EventID)
	f.get(token, bad, 404, "RESOURCE_NOT_FOUND")
	f.sql("UPDATE deliveries SET lease_credential_generation=lease_credential_generation-1 WHERE event_id=?", items[0].EventID)
	f.sql("UPDATE deliveries SET lease_started_at='2000-01-01T00:00:00.000000000Z',lease_until='2000-01-01T00:02:00.000000000Z' WHERE event_id=?", items[0].EventID)
	f.get(token, bad, 404, "RESOURCE_NOT_FOUND")
	f.sql("UPDATE bots SET enabled=0 WHERE id=?", f.bot.Bot.ID)
	f.get(token, bad, 403, "FORBIDDEN")
	f.get(f.android.Token, nil, 200, downloadBytes)
	f.sql("UPDATE sessions SET revoked=1 WHERE client_type='android'")
	f.get(f.android.Token, map[string]string{"If-None-Match": f.tag}, 401, "AUTHENTICATION_REQUIRED")
	f.sql("ALTER TABLE bot_credentials RENAME TO unavailable_credentials")
	f.get(token, bad, 503, "INSTANCE_UNAVAILABLE")
}

func TestAttachmentDownloadHTTPFileErrors(t *testing.T) {
	f := downloadHTTP(t)
	key := filepath.Join(f.directory, f.key)
	if err := os.Rename(key, key+".bak"); err != nil {
		t.Fatal(err)
	}
	cond := map[string]string{"Range": "bytes=999-", "If-None-Match": "*"}
	f.get(f.bot.APIToken.Token, cond, 404, "RESOURCE_NOT_FOUND")
	f.get(f.android.Token, cond, 404, "ATTACHMENT_MISSING")
	if err := os.Symlink(key+".bak", key); err != nil {
		t.Fatal(err)
	}
	f.get(f.android.Token, cond, 503, "SERVICE_UNAVAILABLE")
	f.route = "/api/v1/attachments/../" + f.key + "?secret=" + f.key
	f.get(f.android.Token, cond, 400, "INVALID_REQUEST")
	f.route = "/api/v1/attachments/..%2F" + f.key
	f.get(f.android.Token, cond, 404, "RESOURCE_NOT_FOUND")
}

// 在首字节写出点暂停真实 TLS 下载，确保另一写事务能进入并观测到下载引用。
type blockedDownload struct {
	http.ResponseWriter
	started chan struct{}
	resume  chan struct{}
	fail    bool
}

func (b *blockedDownload) Write(p []byte) (int, error) {
	if b.started != nil {
		close(b.started)
		b.started = nil
		<-b.resume
	}
	if b.fail {
		return 0, io.ErrClosedPipe
	}
	return b.ResponseWriter.Write(p)
}

func TestAttachmentDownloadHTTPProtection(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("writeFailure=%t", fail), func(t *testing.T) {
			u := uploadHTTP(t, attachments.DefaultLimits())
			handler := u.server.Config.Handler
			started, resume := make(chan struct{}), make(chan struct{})
			defer func() {
				if resume != nil {
					close(resume)
				}
			}()
			// 在首次请求前配置，避免更换活动服务的 Handler。
			gate := resume
			u.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Test-Block") == "true" {
					w = &blockedDownload{w, started, gate, fail}
				}
				handler.ServeHTTP(w, r)
			})
			f := uploadForDownload(t, u)
			cleanup := func(wantActive bool) {
				t.Helper()
				err := f.store.Write(t.Context(), func(tx *sql.Tx) error {
					active, err := attachments.DownloadActiveTx(tx, f.key)
					if err != nil {
						return err
					}
					if active != wantActive {
						return fmt.Errorf("活动下载状态 %t", active)
					}
					if active {
						return nil
					}
					// 使用无消息和投递引用的夹具模拟清理标记；正式清理任务另验。
					_, err = tx.Exec("UPDATE attachments SET state='deleting' WHERE id=?", f.id)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			req, err := http.NewRequestWithContext(t.Context(), "GET", f.server.URL+f.route, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-RelayNest-Instance-ID", f.instanceID)
			req.Header.Set("Authorization", "Bearer "+f.android.Token)
			req.Header.Set("X-Test-Block", "true")
			client := f.server.Client()
			client.CloseIdleConnections()
			done := make(chan error, 1)
			go func() {
				resp, err := client.Do(req)
				if err == nil {
					defer resp.Body.Close()
					var body []byte
					body, err = io.ReadAll(resp.Body)
					if err == nil && (resp.StatusCode != 200 || string(body) != downloadBytes) {
						err = fmt.Errorf("下载响应异常 %d", resp.StatusCode)
					}
				}
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatal("下载提前结束", err)
			case <-time.After(10 * time.Second):
				t.Fatal("下载没有开始")
			}
			cleanup(true)
			close(resume)
			resume = nil
			select {
			case err := <-done:
				if (err != nil) != fail {
					t.Fatal("写失败状态错误", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("下载没有结束")
			}
			cleanup(false)
			f.get(f.android.Token, nil, 404, "RESOURCE_NOT_FOUND")
		})
	}
}

func TestAttachmentDownloadHTTPRecheck(t *testing.T) {
	f := downloadHTTP(t)
	for _, tc := range []struct {
		sql    string
		status int
		code   string
	}{
		{"UPDATE sessions SET revoked=1", 401, "AUTHENTICATION_REQUIRED"},
		{"UPDATE instance_identity SET instance_id='00000000-0000-4000-8000-000000000099' WHERE id=1", 409, "INSTANCE_MISMATCH"},
		{"SELECT RAISE(ABORT,'private')", 503, "SERVICE_UNAVAILABLE"},
	} {
		f.sql("CREATE TRIGGER fail_download AFTER UPDATE OF idle_expires_at ON sessions BEGIN " + tc.sql + "; END")
		f.get(f.android.Token, map[string]string{"If-None-Match": "*"}, tc.status, tc.code)
		f.sql("DROP TRIGGER fail_download")
		err := f.store.Write(t.Context(), func(tx *sql.Tx) error {
			active, err := attachments.DownloadActiveTx(tx, f.key)
			if active {
				return fmt.Errorf("回滚后仍占用文件")
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		f.get(f.android.Token, nil, 200, downloadBytes)
	}
}
