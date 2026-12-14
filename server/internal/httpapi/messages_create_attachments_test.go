package httpapi

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCreateAttachmentsValidation(t *testing.T) {
	f := setupMessageHTTP(t)
	token := f.first.APIToken.Token
	body := func(item string) string { return `{"format":"plain","attachments":[` + item + `]}` }
	file := `{"id":"` + messageKey + `","kind":"file"}`
	missing := `{"id":"11111111-1111-4111-8111-111111111111","kind":"file"}`
	f.exec(t, `INSERT INTO attachments(id,bot_id,kind,filename,media_type,storage_key,state,size,sha256,created_at)
 VALUES(?,?,'file','private-name','text/plain','private-path','ready',3,zeroblob(32),'2026-01-01T00:00:00Z')`, messageKey, f.first.Bot.ID)
	var items []string
	for i := 0; i < 11; i++ {
		items = append(items, fmt.Sprintf(`{"id":"11111111-1111-4111-8111-%012d","kind":"file"}`, i))
	}
	before := f.state(t)
	for _, tc := range []struct {
		token, item string
		status      int
	}{
		{token, missing, 404},
		{f.second.APIToken.Token, file, 404},
		{token, strings.Replace(file, "file", "image", 1), 422},
		{token, file + "," + strings.Replace(file, messageKey, strings.ToUpper(messageKey), 1), 422},
		{token, strings.Join(items, ","), 422},
		{token, `{"kind":"file"}`, 422},
		{token, `{"id":"` + messageKey + `","kind":"image","kind":"file"}`, 400},
		{token, `{"id":"` + messageKey + `","kind":"file","position":1}`, 400},
		{f.first.WebhookKey.Key, file, 401},
	} {
		status, raw := f.request(t, tc.token, messageKey, body(tc.item), "")
		if status != tc.status || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), messageKey) ||
			(status == 404 && !strings.Contains(string(raw), "RESOURCE_NOT_FOUND")) {
			t.Fatalf("want %d got %d %s", tc.status, status, raw)
		}
	}
	for _, state := range []string{"staging", "deleting", "missing"} {
		f.exec(t, "UPDATE attachments SET state=?", state)
		status, raw := f.request(t, token, messageKey, body(file), "")
		if status != 404 || !strings.Contains(string(raw), "RESOURCE_NOT_FOUND") {
			t.Fatal(state, status, string(raw))
		}
	}
	if !reflect.DeepEqual(before, f.state(t)) {
		t.Fatal("无效创建产生写入")
	}
}
