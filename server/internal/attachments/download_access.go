package attachments

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
)

// 始终从指定附件的反向索引开始，避免为单个下载扫描整个 Bot 的历史或队列。
const sentDownload = `SELECT 1 FROM message_attachments ma CROSS JOIN messages m
 WHERE ma.attachment_id=? AND ma.kind=? AND m.id=ma.message_id
 AND m.bot_id=? AND m.sender='application' LIMIT 1`

// 0020 仅捕获不可变普通消息快照。回调的 interaction_attachments 只保护文件。
const leasedDownload = `SELECT d.lease_started_at,d.lease_until
 FROM delivery_attachments da CROSS JOIN deliveries d
 WHERE da.attachment_id=? AND d.event_id=da.event_id AND d.bot_id=?
 AND d.state='leased' AND d.lease_credential_generation=?
 AND d.lease_started_at<=? AND d.lease_until>? LIMIT 1`

const leaseUTC = "2006-01-02T15:04:05.000000000Z"

// BotDownloadTx 仅返回写事务内的候选。调用方须在同一事务取得下载引用，
// 传播错误并等待提交成功后才可打开文件。身份发现成功后任何错误都不得回退管理员。
func (r *Repository) BotDownloadTx(ctx context.Context, tx *sql.Tx, identity bots.Identity, id string) (Attachment, error) {
	if ctx == nil || tx == nil || r == nil || r.now == nil {
		return Attachment{}, ErrInvalid
	}
	// Webhook 也可能通过 Send，必须先限定 API 凭据。两项能力分别取身份与当前授权的交集。
	if identity.Kind() != bots.APIToken {
		return Attachment{}, bots.ErrForbidden
	}
	bot := identity.BotID()
	send := bots.AuthorizeTx(ctx, tx, identity, bot, bots.Send)
	if send != nil && !errors.Is(send, bots.ErrForbidden) {
		return Attachment{}, send
	}
	receive := bots.AuthorizeTx(ctx, tx, identity, bot, bots.Download)
	if receive != nil && (!errors.Is(receive, bots.ErrForbidden) || send != nil) {
		return Attachment{}, receive
	}
	a, err := r.downloadReadyTx(ctx, tx, id)
	if err != nil {
		return Attachment{}, err
	}
	if a.BotID != bot {
		return Attachment{}, bots.ErrNotFound
	}
	if send == nil {
		var allowed int
		err = tx.QueryRowContext(ctx, sentDownload, a.ID, a.Kind, bot).Scan(&allowed)
		if err == nil {
			return a, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Attachment{}, err
		}
	}
	if receive == nil {
		now := r.now().UTC().Format(leaseUTC)
		var start, end string
		err = tx.QueryRowContext(ctx, leasedDownload, a.ID, bot, identity.Generation(), now, now).Scan(&start, &end)
		if err == nil {
			// 与投递回收保持一致，不能让损坏的时间字符串按字典序获得长期授权。
			from, e1 := time.Parse(leaseUTC, start)
			until, e2 := time.Parse(leaseUTC, end)
			if e1 != nil || e2 != nil || from.Year() < 1 || from.IsZero() || from.Format(leaseUTC) != start || until.Format(leaseUTC) != end || until.Sub(from) > 10*time.Minute {
				return Attachment{}, bots.ErrAPIIdentityUnavailable
			}
			return a, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Attachment{}, err
		}
	}
	return Attachment{}, bots.ErrNotFound
}

// AdministratorDownloadTx 仅限 Android 的 WithAuthorizedWrite 回调，sessionID 取自同一
// 已绑定实例的受信会话。单管理员可访问仍存在的 ready 附件，包括停用 Bot 的历史。
// 与 BotDownloadTx 一样，候选不能代替下载引用或跨事务复用。
func (r *Repository) AdministratorDownloadTx(ctx context.Context, tx *sql.Tx, sessionID, id string) (Attachment, error) {
	if ctx == nil || tx == nil || r == nil || r.now == nil {
		return Attachment{}, ErrInvalid
	}
	now := r.now().UnixNano()
	var device string
	err := tx.QueryRowContext(ctx, `SELECT s.device_id FROM sessions s JOIN administrator a
 ON a.id=1 AND a.auth_generation=s.auth_generation WHERE s.id=? AND s.client_type='android'
 AND s.revoked=0 AND s.idle_expires_at>? AND s.absolute_expires_at>?`, sessionID, now, now).Scan(&device)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !idempotency.ValidKey(device) {
		return Attachment{}, bots.ErrUnauthorized
	}
	if err != nil {
		return Attachment{}, err
	}
	return r.downloadReadyTx(ctx, tx, id)
}

func (r *Repository) downloadReadyTx(ctx context.Context, tx *sql.Tx, id string) (Attachment, error) {
	if !idempotency.ValidKey(id) {
		return Attachment{}, bots.ErrNotFound
	}
	a, err := r.ReadyTx(ctx, tx, strings.ToLower(id))
	if errors.Is(err, ErrNotReady) {
		return Attachment{}, bots.ErrNotFound
	}
	if err != nil {
		return Attachment{}, err
	}
	return a, nil
}
