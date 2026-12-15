package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/changes"
	"relaynest/server/internal/delivery"
)

type ClaimHandler struct {
	bots   *bots.Repository
	poller *delivery.Poller
}

func NewClaimHandler(repo *bots.Repository, poller *delivery.Poller) *ClaimHandler {
	return &ClaimHandler{bots: repo, poller: poller}
}

type claimedDelivery struct {
	DeliveryID      string           `json:"delivery_id"`
	EventID         string           `json:"event_id"`
	Attempt         int64            `json:"attempt"`
	RetryGeneration changes.Sequence `json:"retry_generation"`
	LeaseToken      string           `json:"lease_token"`
	LeaseUntil      time.Time        `json:"lease_until"`
	Event           json.RawMessage  `json:"event"`
}

func (h *ClaimHandler) ClaimEvents(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.bots == nil || h.poller == nil {
		botError(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	identity, ok := h.receiveIdentity(w, r)
	if !ok {
		return
	}
	req, ok := decodeClaim(w, r)
	if !ok {
		return
	}
	batch, err := h.poller.Claim(r.Context(), identity, req)
	switch {
	case err == nil:
		// 只发布提交后的租约与原始事件快照，空队列也固定返回数组。
		out := make([]claimedDelivery, len(batch))
		for i, d := range batch {
			out[i] = claimedDelivery{DeliveryID: d.DeliveryID, EventID: d.EventID, Attempt: d.Attempt, RetryGeneration: d.RetryGeneration, LeaseToken: d.LeaseToken, LeaseUntil: d.LeaseUntil.UTC(), Event: d.Event}
		}
		botJSON(w, 200, struct {
			Deliveries []claimedDelivery `json:"deliveries"`
		}{out})
	case errors.Is(err, delivery.ErrInvalidClaim):
		botError(w, 422, "VALIDATION_FAILED")
	case errors.Is(err, bots.ErrUnauthorized):
		botError(w, 401, "AUTHENTICATION_REQUIRED")
	case errors.Is(err, bots.ErrForbidden):
		// 事务复核统一拒绝停用与撤权。只为区分错误码重查当前身份，绝不重新领取。
		if _, ok := h.receiveIdentity(w, r); ok {
			botError(w, 403, "BOT_CAPABILITY_REQUIRED")
		}
	case errors.Is(err, delivery.ErrTooManyWaiters):
		w.Header().Set("Retry-After", "1")
		probeHeaders(w)
		probeError(w, 429, "RATE_LIMITED", http.StatusText(429), true)
	default:
		botError(w, 503, "SERVICE_UNAVAILABLE")
	}
}

func (h *ClaimHandler) receiveIdentity(w http.ResponseWriter, r *http.Request) (bots.Identity, bool) {
	headers := r.Header.Values("Authorization")
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(headers) != 1 || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		botError(w, 401, "AUTHENTICATION_REQUIRED")
		return bots.Identity{}, false
	}
	identity, match, err := h.bots.DiscoverAPIIdentity(r.Context(), parts[1])
	switch {
	case match == bots.APIMatched && errors.Is(err, bots.ErrForbidden):
		botError(w, 409, "BOT_DISABLED")
	case err != nil || match == bots.APIUnavailable:
		botError(w, 503, "SERVICE_UNAVAILABLE")
	case match != bots.APIMatched:
		botError(w, 401, "AUTHENTICATION_REQUIRED")
	case !identity.Capabilities().Receive:
		botError(w, 403, "BOT_CAPABILITY_REQUIRED")
	default:
		return identity, true
	}
	return bots.Identity{}, false
}

func decodeClaim(w http.ResponseWriter, r *http.Request) (delivery.ClaimRequest, bool) {
	var in delivery.ClaimRequest
	raw, ok := readMessageBody(w, r)
	if !ok {
		return in, false
	}
	var fields map[string]json.RawMessage
	if !utf8.Valid(raw) || !exactMessageKeys(raw, true, "consumer_id", "wait_seconds", "limit") ||
		json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields["consumer_id"], &in.ConsumerID) != nil || !validCallbackEscapes(fields["consumer_id"]) {
		botError(w, 400, "INVALID_REQUEST")
		return in, false
	}
	if in.ConsumerID == "" || utf8.RuneCountInString(in.ConsumerID) > 128 {
		botError(w, 422, "VALIDATION_FAILED")
		return in, false
	}
	// 省略时保留 nil，由 Poller 应用默认值；显式零等待不能回退到默认值。
	for _, field := range []struct {
		name     string
		min, max int64
		target   **int
	}{
		{"wait_seconds", 0, 30, &in.WaitSeconds}, {"limit", 1, 100, &in.Limit},
	} {
		value, exists := fields[field.name]
		if !exists {
			continue
		}
		n, valid := parseEditRevision(string(value))
		if !valid && string(value) != "null" {
			botError(w, 400, "INVALID_REQUEST")
			return in, false
		}
		if !valid || n < field.min || n > field.max {
			botError(w, 422, "VALIDATION_FAILED")
			return in, false
		}
		v := int(n)
		*field.target = &v
	}
	return in, true
}
