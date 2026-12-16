package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"relaynest/server/internal/bots"
)

func TestDeliveryLeaseDecode(t *testing.T) {
	const id = "42E088BA-9DF1-49FA-9878-000000000001"
	const prefix = `{"consumer_id":"one","lease_token":"t"`
	const renew = prefix + `,"extend_seconds":`
	for _, tc := range []struct {
		op   bots.Operation
		body string
		want int
	}{
		{bots.ACK, `{}`, 400}, {bots.ACK, `null`, 400}, {bots.ACK, prefix + "}{}", 400},
		{bots.ACK, prefix + `,"lease_\u0074oken":"t"}`, 400}, {bots.ACK, prefix + `,"Lease_token":"t"}`, 400},
		{bots.ACK, prefix + `,"bot_id":"x"}`, 400}, {bots.ACK, renew + "1}", 400},
		{bots.ACK, `{"consumer_id":"one","lease_token":"\udc00"}`, 400},
		{bots.ACK, `{"consumer_id":"one","lease_token":"` + "\xff" + `"}`, 400},
		{bots.ACK, `{"consumer_id":"one","lease_token":null}`, 422},
		{bots.ACK, `{"consumer_id":"one","lease_token":""}`, 422},
		{bots.ACK, `{"consumer_id":"` + strings.Repeat("猫", 129) + `","lease_token":"t"}`, 422},
		{bots.ACK, strings.Repeat(" ", 262145), 413},
		{bots.Renew, prefix + "}", 400}, {bots.Renew, renew + `"1"}`, 400}, {bots.Renew, renew + "1.000000000000000001}", 400},
		{bots.Renew, renew + "0}", 422}, {bots.Renew, renew + "121}", 422}, {bots.Renew, renew + "null}", 422},
		{bots.Renew, renew + "1.2e2}", 200}, {bots.ACK, prefix + "}", 200},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		req, seconds, ok := decodeDeliveryLease(w, r, tc.op)
		if ok != (tc.want == 200) || w.Code != tc.want || !ok && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("解析 %q 返回 %d，预期 %d", tc.body[:min(len(tc.body), 80)], w.Code, tc.want)
		}
		if ok && (req.ConsumerID != "one" || req.LeaseToken != "t" || req.DeliveryID != strings.ToLower(id) || tc.op == bots.Renew && seconds != 120) {
			t.Error("合法租约请求解析错误")
		}
	}
}
