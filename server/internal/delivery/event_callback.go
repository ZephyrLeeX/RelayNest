package delivery

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"time"
	"unicode/utf8"

	"relaynest/server/internal/idempotency"
)

// 保留 SQLite 的实际类型，防止 NULL、BLOB 被转换为合法的空串或文本。
type interaction struct {
	botID, messageID, revision, buttonID, data, adminID, deviceID, createdAt any
}

// 精确区分字段名并拒绝重复键，避免结构体解码的大小写折叠与后值覆盖。
func eventFields(raw []byte) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		var value json.RawMessage
		if err != nil || !ok || fields[name] != nil || dec.Decode(&value) != nil {
			return nil
		}
		fields[name] = value
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return fields
}

func validEvent(payload, botID string, e interaction) bool {
	if !utf8.ValidString(payload) {
		return false
	}
	fields := eventFields([]byte(payload))
	var kind string
	if json.Unmarshal(fields["type"], &kind) != nil {
		return false
	}
	switch kind {
	case "message.created":
		if e.botID != nil || len(fields) != 2 {
			return false
		}
		// 保留旧快照的最低必需字段，不从当前消息补齐或重建事件。
		m := eventFields(fields["message"])
		for k := range m {
			switch k {
			case "id", "bot_id", "bot_seq", "revision", "sender", "format", "text", "attachments", "reply_to_message_id", "buttons", "created_at", "updated_at":
			default:
				return false
			}
		}
		var id, bot, sender string
		return json.Unmarshal(m["id"], &id) == nil && idempotency.ValidKey(id) &&
			json.Unmarshal(m["bot_id"], &bot) == nil && bot == botID &&
			json.Unmarshal(m["sender"], &sender) == nil && sender == "administrator"
	case "button.callback":
		return e.botID == botID && e.matches(fields)
	}
	return false
}

func (e interaction) matches(fields map[string]json.RawMessage) bool {
	revision, ok := e.revision.(int64)
	if !ok || revision < 1 || len(fields) != 8 || string(fields["message_revision"]) != strconv.FormatInt(revision, 10) {
		return false
	}
	for name, stored := range map[string]any{
		"message_id": e.messageID, "button_id": e.buttonID, "callback_data": e.data,
		"administrator_id": e.adminID, "device_id": e.deviceID, "created_at": e.createdAt,
	} {
		// 指针区分 null 和合法空串；逐字核对，不裁剪、不回写。
		var value *string
		if json.Unmarshal(fields[name], &value) != nil || value == nil || *value != stored {
			return false
		}
		switch name {
		case "message_id", "administrator_id", "device_id":
			if !idempotency.ValidKey(*value) {
				return false
			}
		case "created_at":
			stamp, err := time.Parse(time.RFC3339Nano, *value)
			if err != nil || stamp.IsZero() || stamp.Year() < 1 || stamp.UTC().Format(time.RFC3339Nano) != *value {
				return false
			}
		case "button_id":
			if *value == "" {
				return false
			}
		case "callback_data":
			if len(*value) > 4096 {
				return false
			}
		}
	}
	return true
}
