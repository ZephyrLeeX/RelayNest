package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/messages"
)

// MessageEditHandler 使用装配层提供的真实短写事务提交业务和响应候选。
type MessageEditHandler struct {
	bots     *bots.Repository
	messages *messages.Repository
	write    func(context.Context, func(*sql.Tx) error) error
}

func NewMessageEditHandler(b *bots.Repository, m *messages.Repository, write func(context.Context, func(*sql.Tx) error) error) *MessageEditHandler {
	return &MessageEditHandler{bots: b, messages: m, write: write}
}

func (h *MessageEditHandler) EditBotMessage(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.bots == nil || h.messages == nil || h.write == nil {
		botError(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	identity, ok := authorizeBotMessageSend(w, r, h.bots)
	if !ok {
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
	request, ok := decodeMessageEdit(w, r)
	if !ok {
		return
	}
	in := messages.EditApplicationInput{
		EditCurrentReplyInput: messages.EditCurrentReplyInput{
			EditTextButtonsInput: messages.EditTextButtonsInput{
				BotID: identity.BotID(), MessageID: id, ExpectedRevision: request.ExpectedRevision,
				Format: request.Format, Text: request.Text, Buttons: request.Buttons,
			},
			ReplyToMessageID: request.ReplyToMessageID,
		},
		Attachments: request.Attachments,
	}
	var out messageResponse
	err := h.write(r.Context(), func(tx *sql.Tx) error {
		edited, err := h.messages.EditIdempotentApplicationTx(r.Context(), tx, identity, keys[0], in)
		if err != nil {
			return err
		}
		// 投影不可发布的候选也必须回滚，响应只使用本事务核准的快照。
		out, err = projectHistoryMessage(edited.Message)
		if err != nil {
			return err
		}
		return r.Context().Err()
	})
	switch {
	case err == nil:
		botJSON(w, 200, out)
	case errors.Is(err, messages.ErrRevisionConflict):
		botError(w, 409, "REVISION_CONFLICT")
	case errors.Is(err, messages.ErrHistoryNotFound), errors.Is(err, messages.ErrEditAttachmentUnavailable):
		botError(w, 404, "RESOURCE_NOT_FOUND")
	default:
		messageError(w, err)
	}
}

type messageEditRequest struct {
	messages.CreateRequest
	ExpectedRevision int64 `json:"-"`
}

func decodeMessageEdit(w http.ResponseWriter, r *http.Request) (messageEditRequest, bool) {
	var in messageEditRequest
	raw, ok := readMessageBody(w, r)
	if !ok {
		return in, false
	}
	if !utf8.Valid(raw) || !exactMessageKeys(raw, true, "format", "text", "attachments", "reply_to_message_id", "buttons", "expected_revision") {
		botError(w, 400, "INVALID_REQUEST")
		return in, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &in) != nil ||
		fields["format"] == nil || fields["expected_revision"] == nil {
		botError(w, 400, "INVALID_REQUEST")
		return in, false
	}
	revision := strings.TrimSpace(string(fields["expected_revision"]))
	if revision != "null" {
		value, ok := parseEditRevision(revision)
		if !ok {
			botError(w, 400, "INVALID_REQUEST")
			return in, false
		}
		in.ExpectedRevision = value
	}
	for key, value := range fields {
		if key != "reply_to_message_id" && strings.TrimSpace(string(value)) == "null" {
			botError(w, 422, "VALIDATION_FAILED")
			return in, false
		}
	}
	if !validEditButtonFields(fields["buttons"]) {
		botError(w, 422, "VALIDATION_FAILED")
		return in, false
	}
	return in, true
}

// parseEditRevision 读取已验证 JSON 结构中的数字。只用十进制位移判断整数，
// 不转浮点；补零前先限制为 int64 的十进制位数。
func parseEditRevision(number string) (int64, bool) {
	mantissa, negative := strings.CutPrefix(number, "-")
	if len(mantissa) == 0 || mantissa[0] < '0' || mantissa[0] > '9' {
		return 0, false
	}
	var exponent string
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		mantissa, exponent = mantissa[:i], mantissa[i+1:]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return 0, true
	}
	scale := int64(len(fraction))
	if exponent != "" {
		// 非零数在请求体长度限制内不可能抵消超过 int32 范围的指数。
		shift, err := strconv.ParseInt(exponent, 10, 32)
		if err != nil {
			return 0, false
		}
		scale -= shift
	}
	if scale > 0 {
		if scale >= int64(len(digits)) {
			return 0, false
		}
		split := len(digits) - int(scale)
		if strings.Trim(digits[split:], "0") != "" {
			return 0, false
		}
		digits = digits[:split]
	} else if scale < 0 {
		const maxInt64Digits = 19
		if -scale > maxInt64Digits-int64(len(digits)) {
			return 0, false
		}
		digits += strings.Repeat("0", int(-scale))
	}
	if negative {
		digits = "-" + digits
	}
	revision, err := strconv.ParseInt(digits, 10, 64)
	return revision, err == nil
}

// 每种按钮只能携带自己的字段，不能靠 Go 指针把显式 null 当成省略。
func validEditButtonFields(raw json.RawMessage) bool {
	if raw == nil {
		return true
	}
	var rows [][]map[string]json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return false
	}
	for _, row := range rows {
		for _, button := range row {
			url, hasURL := button["url"]
			callback, hasCallback := button["callback_data"]
			if hasURL == hasCallback || (hasURL && strings.TrimSpace(string(url)) == "null") ||
				(hasCallback && strings.TrimSpace(string(callback)) == "null") {
				return false
			}
		}
	}
	return true
}
