package messages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

// ErrTooLarge 供传输层映射 413，不能截断正文后继续创建。
var ErrTooLarge = errors.New("messages: text exceeds byte limit")

const (
	CreateBotMessage     = "createBotMessage"
	CreateWebhookMessage = "createWebhookMessage"
	CreateClientMessage  = "createClientMessage"
)

type AttachmentReference struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}
type Button struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	URL          *string `json:"url,omitempty"`
	CallbackData *string `json:"callback_data,omitempty"`
}

// CreateRequest 对应冻结创建载荷，传输层仍须拒绝未知字段及非法 null。
// 仅 Webhook 幂等创建入口支持按钮。
type CreateRequest struct {
	Format           string                `json:"format"`
	Text             string                `json:"text"`
	Attachments      []AttachmentReference `json:"attachments"`
	ReplyToMessageID *string               `json:"reply_to_message_id"`
	Buttons          [][]Button            `json:"buttons"`
}

func createDigest(botID string, in CreateRequest) ([32]byte, error) {
	// 省略、null 与空数组归一；正文和数组顺序逐字保留，不 trim Markdown。
	if in.Attachments == nil {
		in.Attachments = []AttachmentReference{}
	}
	if in.Buttons == nil {
		in.Buttons = [][]Button{}
	}
	data, err := json.Marshal(struct {
		BotID   string        `json:"bot_id"`
		Request CreateRequest `json:"request"`
	}{botID, in})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(data), nil
}
func validateCreate(botID, key string, in CreateRequest) error {
	if botID == "" || !idempotency.ValidKey(key) {
		return ErrInvalid
	}
	if len(in.Text) > 64*1024 {
		return ErrTooLarge
	}
	if in.ReplyToMessageID != nil && !idempotency.ValidKey(*in.ReplyToMessageID) {
		return ErrInvalid
	}
	if (in.Format != "plain" && in.Format != "markdown") || !utf8.ValidString(in.Text) {
		return ErrInvalid
	}
	return nil
}

// CreateIdempotentApplication 仅在成功提交后发布结果；失败清空所有候选。
func (r *Repository) CreateIdempotentApplication(ctx context.Context, identity bots.Identity, key string, in CreateRequest, targets []PushTarget) (Created, error) {
	var candidate Created
	err := r.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		candidate, err = r.CreateIdempotentApplicationTx(ctx, tx, identity, key, in, targets)
		return err
	})
	if err != nil {
		return Created{}, err
	}
	return candidate, nil
}

// CreateIdempotentApplicationTx 与消息、changes、pending 共用事务。重放前也必须
// 复核当前凭据代次及能力，撤销 Token 不能换回结果。返回值仅是提交前候选。
func (r *Repository) CreateIdempotentApplicationTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, key string, in CreateRequest, targets []PushTarget) (Created, error) {
	if tx == nil {
		return Created{}, ErrInvalid
	}
	// 仅检查目标 Bot 能接收点击事件，Webhook 本身没有领取权限。
	authorize := func() error {
		if err := bots.AuthorizeTx(ctx, tx, identity, identity.BotID(), bots.Send); err != nil {
			return err
		}
		if identity.Kind() == bots.WebhookKey && editHasCallback(in.Buttons) {
			var receive bool
			if err := tx.QueryRowContext(ctx, "SELECT can_receive FROM bots WHERE id=?", identity.BotID()).Scan(&receive); err != nil {
				return err
			}
			if !receive {
				return bots.ErrForbidden
			}
		}
		return nil
	}
	if err := authorize(); err != nil {
		return Created{}, err
	}
	op := CreateBotMessage
	if identity.Kind() == bots.WebhookKey {
		op = CreateWebhookMessage
	}
	scope := idempotency.Scope{Identity: "bot:" + identity.BotID(), Operation: op, Key: key}
	out, err := r.createIdempotentTx(ctx, tx, scope, identity.BotID(), in, Application, targets)
	if err != nil {
		return Created{}, err
	}
	// 首次创建回调及回执落库后再次确认凭据代次与发送权限。
	if err := authorize(); err != nil {
		return Created{}, err
	}
	return out, nil
}

// CreateIdempotentAdministratorTx 仅供 SessionStore.WithAuthorizedWrite 所拥有的
// 同一事务调用，不认证管理员，不提供绕过会话及 G1 的公开管理员包装器。
func (r *Repository) CreateIdempotentAdministratorTx(ctx context.Context, tx *sql.Tx, botID, key string, in CreateRequest, targets []PushTarget) (Created, error) {
	if tx == nil {
		return Created{}, ErrInvalid
	}
	var enabled, receive bool
	if err := tx.QueryRowContext(ctx, `SELECT enabled,can_receive FROM bots WHERE id=?`, botID).Scan(&enabled, &receive); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Created{}, bots.ErrNotFound
		}
		return Created{}, err
	}
	if !enabled || !receive {
		return Created{}, bots.ErrForbidden
	}
	scope := idempotency.Scope{Identity: "administrator", Operation: CreateClientMessage, Key: key}
	return r.createIdempotentTx(ctx, tx, scope, botID, in, Administrator, targets)
}

func (r *Repository) createIdempotentTx(ctx context.Context, tx *sql.Tx, scope idempotency.Scope, botID string, in CreateRequest, sender Sender, targets []PushTarget) (Created, error) {
	if err := validateCreate(botID, scope.Key, in); err != nil {
		return Created{}, err
	}
	// 合法 UUID 统一大小写。无效输入仍按原字段查重，保持同键异载荷冲突优先。
	var attachmentErr error
	if len(in.Attachments) > 0 {
		var refs []AttachmentReference
		refs, attachmentErr = normalizeEditAttachments(in.Attachments)
		if attachmentErr == nil {
			in.Attachments = refs
		}
	}
	var buttons []byte
	if scope.Operation == CreateWebhookMessage {
		// 在计算摘要前拒绝非法 UTF-8，避免与合法替代字符共用同一回执。
		if len(in.Buttons) > 0 {
			validated, err := validateButtons(in.Buttons)
			if err != nil {
				return Created{}, err
			}
			buttons = validated
		}
		if in.ReplyToMessageID != nil {
			reply := strings.ToLower(*in.ReplyToMessageID)
			in.ReplyToMessageID = &reply
		}
	}
	digest, err := createDigest(botID, in)
	if err != nil {
		return Created{}, err
	}
	record, found, err := idempotency.LookupTx(ctx, tx, scope, digest)
	if err != nil {
		return Created{}, err
	}
	if found {
		var original Created
		if err = json.Unmarshal(record.Result, &original); err != nil {
			return Created{}, err
		}
		if !slices.Equal(original.Attachments, in.Attachments) || original.Message.BotID != botID || original.Message.ID != record.MessageID {
			return Created{}, ErrAffectedRows
		}
		if scope.Operation == CreateWebhookMessage {
			m := original.Message
			if len(buttons) == 0 {
				buttons = []byte("[]")
			}
			if m.Sender != Application || m.Revision != 1 || m.Format != in.Format || m.Text != in.Text ||
				!bytes.Equal(m.ButtonsJSON, buttons) || !sameReply(m.ReplyToMessageID, in.ReplyToMessageID) ||
				!sameReply(m.OriginalReplyToMessageID, in.ReplyToMessageID) || original.Delivery != nil || record.DeliveryID != nil ||
				m.CreatedChangeSeq == nil || *m.CreatedChangeSeq != original.LastChangeSeq {
				return Created{}, ErrAffectedRows
			}
		}
		return original, nil
	}
	// 仅首次创建校验附件并读取当前资源，重放不依赖首版附件仍然存在。
	if attachmentErr != nil {
		return Created{}, attachmentErr
	}
	if len(in.Buttons) != 0 && scope.Operation != CreateWebhookMessage {
		return Created{}, ErrUnsupported
	}
	out, err := r.createTx(ctx, tx, TextInput{BotID: botID, Format: in.Format, Text: in.Text, ReplyToMessageID: in.ReplyToMessageID, PushTargets: targets}, sender, in.Attachments, buttons)
	if err != nil {
		return Created{}, err
	}
	// 查重命中已提前返回；管理员 delivery 已追加，使用最终水位快照，不追补旧事件。
	// Webhook 暂不接入首次创建推送。
	if r.firstCreate != nil && scope.Operation != CreateWebhookMessage {
		if err = r.firstCreate(ctx, tx, out); err != nil {
			return Created{}, err
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return Created{}, err
	}
	record = idempotency.Record{Digest: digest, MessageID: out.Message.ID, Result: data}
	if out.Delivery != nil {
		record.DeliveryID = &out.Delivery.DeliveryID
	}
	if err = idempotency.InsertTx(ctx, tx, scope, record); err != nil {
		return Created{}, err
	}
	if len(in.Attachments) > 0 || scope.Operation == CreateWebhookMessage {
		if err := r.verifyCreateSnapshotTx(ctx, tx, scope, record, out); err != nil {
			return Created{}, err
		}
	}
	return out, nil
}

func sameReply(a, b *string) bool { return a == b || (a != nil && b != nil && *a == *b) }
