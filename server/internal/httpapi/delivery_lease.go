package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/delivery"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/storage"
)

type DeliveryLeaseHandler struct {
	claim *ClaimHandler
	store *storage.Store
}

func NewDeliveryLeaseHandler(claim *ClaimHandler, store *storage.Store) *DeliveryLeaseHandler {
	return &DeliveryLeaseHandler{claim: claim, store: store}
}

func (h *DeliveryLeaseHandler) AckDelivery(w http.ResponseWriter, r *http.Request) {
	h.applyLease(w, r, bots.ACK)
}

func (h *DeliveryLeaseHandler) RenewDelivery(w http.ResponseWriter, r *http.Request) {
	h.applyLease(w, r, bots.Renew)
}

func (h *DeliveryLeaseHandler) applyLease(w http.ResponseWriter, r *http.Request, op bots.Operation) {
	if h == nil || h.claim == nil || h.claim.bots == nil || h.store == nil {
		botError(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	// 即使是成功 ACK 的重放，也必须先验证当前 receive 身份。
	identity, ok := h.claim.receiveIdentity(w, r)
	if !ok {
		return
	}
	req, seconds, ok := decodeDeliveryLease(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	var ack delivery.AckReceipt
	var until time.Time
	err := h.store.Write(ctx, func(tx *sql.Tx) error {
		// 等待写锁可能跨过租约截止时间。获取事务后取时，提交成功后才发布回执。
		var err error
		if op == bots.ACK {
			ack, err = delivery.AckTx(ctx, tx, identity, req, time.Now())
		} else {
			until, err = delivery.RenewTx(ctx, tx, identity, req, seconds, time.Now())
		}
		return err
	})
	switch {
	case err == nil && op == bots.ACK:
		botJSON(w, 200, struct {
			DeliveryID string    `json:"delivery_id"`
			EventID    string    `json:"event_id"`
			State      string    `json:"state"`
			AckedAt    time.Time `json:"acked_at"`
		}{ack.DeliveryID, ack.EventID, "acked", ack.AckedAt.UTC()})
	case err == nil:
		botJSON(w, 200, struct {
			DeliveryID string    `json:"delivery_id"`
			LeaseUntil time.Time `json:"lease_until"`
		}{req.DeliveryID, until.UTC()})
	case errors.Is(err, bots.ErrUnauthorized):
		botError(w, 401, "AUTHENTICATION_REQUIRED")
	case errors.Is(err, bots.ErrForbidden):
		// 与领取一致，仅重查身份区分停用、撤权，不重试写入。
		if _, ok := h.claim.receiveIdentity(w, r); ok {
			botError(w, 403, "BOT_CAPABILITY_REQUIRED")
		}
	case errors.Is(err, bots.ErrNotFound):
		botError(w, 404, "RESOURCE_NOT_FOUND")
	case errors.Is(err, delivery.ErrLeaseConflict):
		botError(w, 409, "LEASE_CONFLICT")
	case errors.Is(err, delivery.ErrLeaseLimitExceeded):
		botError(w, 409, "LEASE_LIMIT_EXCEEDED")
	case errors.Is(err, delivery.ErrInvalidLease):
		botError(w, 422, "VALIDATION_FAILED")
	default:
		botError(w, 503, "SERVICE_UNAVAILABLE")
	}
}

func decodeDeliveryLease(w http.ResponseWriter, r *http.Request, op bots.Operation) (delivery.LeaseRequest, int, bool) {
	var req delivery.LeaseRequest
	id := r.PathValue("id")
	if !idempotency.ValidKey(id) {
		botError(w, 422, "VALIDATION_FAILED")
		return req, 0, false
	}
	req.DeliveryID = strings.ToLower(id)
	raw, ok := readMessageBody(w, r)
	if !ok {
		return req, 0, false
	}
	keys := []string{"consumer_id", "lease_token"}
	if op == bots.Renew {
		keys = append(keys, "extend_seconds")
	}
	var fields map[string]json.RawMessage
	if !utf8.Valid(raw) || !exactMessageKeys(raw, true, keys...) || json.Unmarshal(raw, &fields) != nil || len(fields) != len(keys) ||
		json.Unmarshal(fields["consumer_id"], &req.ConsumerID) != nil || !validCallbackEscapes(fields["consumer_id"]) ||
		json.Unmarshal(fields["lease_token"], &req.LeaseToken) != nil || !validCallbackEscapes(fields["lease_token"]) {
		botError(w, 400, "INVALID_REQUEST")
		return req, 0, false
	}
	var seconds int64
	if op == bots.Renew {
		value := string(fields["extend_seconds"])
		seconds, ok = parseEditRevision(value)
		if !ok && value != "null" {
			botError(w, 400, "INVALID_REQUEST")
			return req, 0, false
		}
		if !ok || seconds < 1 || seconds > 120 {
			botError(w, 422, "VALIDATION_FAILED")
			return req, 0, false
		}
	}
	if req.ConsumerID == "" || utf8.RuneCountInString(req.ConsumerID) > 128 || req.LeaseToken == "" {
		botError(w, 422, "VALIDATION_FAILED")
		return req, 0, false
	}
	return req, int(seconds), true
}
