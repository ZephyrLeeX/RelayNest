package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClaimDecode(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{}`, 400}, {`null`, 400}, {`{"consumer_id":"x"}{}`, 400}, {`{"Consumer_id":"x"}`, 400},
		{`{"consumer_id":"x","consumer_\u0069d":"y"}`, 400}, {`{"consumer_id":"x","bot_id":"x"}`, 400},
		{`{"consumer_id":"\udfff"}`, 400}, {`{"consumer_id":"` + "\xff" + `"}`, 400},
		{`{"consumer_id":"x","wait_seconds":"0"}`, 400}, {`{"consumer_id":"x","limit":1.0000000000000001}`, 400},
		{`{"consumer_id":null}`, 422}, {`{"consumer_id":""}`, 422}, {`{"consumer_id":"` + strings.Repeat("猫", 129) + `"}`, 422},
		{`{"consumer_id":"x","wait_seconds":null}`, 422}, {`{"consumer_id":"x","limit":null}`, 422},
		{`{"consumer_id":"x","wait_seconds":-1}`, 422}, {`{"consumer_id":"x","wait_seconds":31}`, 422},
		{`{"consumer_id":"x","limit":0}`, 422}, {`{"consumer_id":"x","limit":101}`, 422},
		{strings.Repeat(" ", 262145), 413},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if _, ok := decodeClaim(w, r); ok || w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("输入 %q，得到 %d，期望 %d", tc.body[:min(64, len(tc.body))], w.Code, tc.status)
		}
	}
	for i, body := range []string{`{"consumer_id":"x"}`, `{"consumer_id":"` + strings.Repeat("😀", 128) + `","wait_seconds":0,"limit":1}`, `{"consumer_id":"\ud83d\ude00","wait_seconds":3e1,"limit":100.0}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		got, ok := decodeClaim(httptest.NewRecorder(), r)
		if !ok || i == 0 && (got.WaitSeconds != nil || got.Limit != nil) || i == 1 && (*got.WaitSeconds != 0 || *got.Limit != 1) || i == 2 && (got.ConsumerID != "😀" || *got.WaitSeconds != 30 || *got.Limit != 100) {
			t.Fatalf("合法输入 %d 解析错误", i)
		}
	}
}
