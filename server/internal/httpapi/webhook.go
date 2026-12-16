package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

// CreateWebhookMessage 只允许独立密钥向路径指定的 Bot 发送标准消息。
func (h *MessageHandler) CreateWebhookMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bot_id")
	if !idempotency.ValidKey(id) {
		botError(w, 404, "RESOURCE_NOT_FOUND")
		return
	}
	id = strings.ToLower(id)
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 || len(r.CookiesNamed("relaynest_session")) != 0 {
		botError(w, 401, "UNAUTHORIZED")
		return
	}
	scheme, secret, ok := strings.Cut(auth[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		botError(w, 401, "UNAUTHORIZED")
		return
	}
	identity, err := h.bots.Authenticate(r.Context(), id, bots.WebhookKey, secret)
	if err != nil {
		messageError(w, err)
		return
	}
	if !identity.Capabilities().Send {
		botError(w, 403, "FORBIDDEN")
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if r.URL.RawQuery != "" || len(keys) != 1 || !idempotency.ValidKey(keys[0]) || len(r.Header.Values("Content-Type")) != 1 {
		botError(w, 400, "INVALID_REQUEST")
		return
	}
	in, ok := decodeMessage(w, r)
	if !ok {
		return
	}
	// 仓储在写事务内复核密钥代次及权限。Webhook 暂不生成首次推送任务。
	out, err := h.messages.CreateIdempotentApplication(r.Context(), identity, keys[0], in, nil)
	if err != nil {
		messageError(w, err)
		return
	}
	// 使用首版快照，重放不读取后续编辑过的按钮。
	response := createdMessageResponse(out)
	if err := json.Unmarshal(out.Message.ButtonsJSON, &response.Buttons); err != nil {
		botError(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	botJSON(w, 201, response)
}
