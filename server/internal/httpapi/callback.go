package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/messages"
)

func (h *MessageHandler) CreateCallback(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.authorize == nil || h.messages == nil {
		botError(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	access, ok := h.authorize(w, r, true)
	if !ok {
		return
	}
	if access.WriteAndroid == nil || access.SessionError == nil {
		botError(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	id := r.PathValue("id")
	if !idempotency.ValidKey(id) {
		botError(w, 422, "VALIDATION_FAILED")
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !idempotency.ValidKey(keys[0]) {
		botError(w, 400, "INVALID_REQUEST")
		return
	}
	in, ok := decodeCallback(w, r)
	if !ok {
		return
	}
	// 来源由同一授权事务提供；续期复核和提交成功后才可发布候选回执。
	var out messages.CallbackReceipt
	err := access.WriteAndroid(r.Context(), func(tx *sql.Tx, sessionID string) error {
		var err error
		out, err = h.messages.CreateCallbackTx(r.Context(), tx, sessionID, id, keys[0], in)
		return err
	})
	switch {
	case err == nil:
		botJSON(w, 201, out)
	case errors.Is(err, messages.ErrCallbackSession):
		botError(w, 401, "AUTHENTICATION_REQUIRED")
	case errors.Is(err, messages.ErrHistoryNotFound):
		botError(w, 404, "RESOURCE_NOT_FOUND")
	case errors.Is(err, messages.ErrButtonStale):
		botError(w, 409, "BUTTON_STALE")
	case errors.Is(err, messages.ErrBotDisabled):
		botError(w, 409, "BOT_DISABLED")
	case errors.Is(err, bots.ErrForbidden), errors.Is(err, bots.ErrNotFound), errors.Is(err, idempotency.ErrConflict), errors.Is(err, idempotency.ErrExpired), errors.Is(err, messages.ErrInvalid):
		messageError(w, err)
	default:
		access.SessionError(w, err)
	}
}

func decodeCallback(w http.ResponseWriter, r *http.Request) (messages.CallbackRequest, bool) {
	var in messages.CallbackRequest
	raw, ok := readMessageBody(w, r)
	if !ok {
		return in, false
	}
	var fields map[string]json.RawMessage
	if !utf8.Valid(raw) || !exactMessageKeys(raw, true, "message_id", "message_revision", "button_id") ||
		json.Unmarshal(raw, &fields) != nil || len(fields) != 3 ||
		json.Unmarshal(fields["message_id"], &in.MessageID) != nil || json.Unmarshal(fields["button_id"], &in.ButtonID) != nil || !validCallbackEscapes(fields["button_id"]) {
		botError(w, 400, "INVALID_REQUEST")
		return in, false
	}
	// 与 PATCH 共用精确十进制解析，等值写法生成同一版本和幂等摘要。
	if revision := string(fields["message_revision"]); revision != "null" {
		in.MessageRevision, ok = parseEditRevision(revision)
		if !ok {
			botError(w, 400, "INVALID_REQUEST")
			return in, false
		}
	}
	if !idempotency.ValidKey(in.MessageID) || in.MessageRevision < 1 || in.ButtonID == "" {
		botError(w, 422, "VALIDATION_FAILED")
		return in, false
	}
	return in, true
}

// 输入已通过 JSON 语法检查。encoding/json 会把孤立代理项替换为 U+FFFD，
// 可能误选 ID 中确实含该字符的按钮，因此要求转义的代理项成对出现。
func validCallbackEscapes(raw json.RawMessage) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		value, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if value < 0xd800 || value > 0xdfff {
			continue
		}
		if value >= 0xdc00 || i+6 >= len(raw) || string(raw[i+1:i+3]) != "\\u" {
			return false
		}
		low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
