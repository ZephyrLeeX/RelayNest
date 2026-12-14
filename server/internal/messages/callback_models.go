package messages

import (
	"errors"
	"time"
)

var (
	ErrButtonStale     = errors.New("messages: stale callback button")
	ErrBotDisabled     = errors.New("messages: bot disabled")
	ErrCallbackSession = errors.New("messages: invalid android session")
)

// CallbackRequest 只选择目标，不接受设备、管理员或按钮参数。
type CallbackRequest struct {
	MessageID       string `json:"message_id"`
	MessageRevision int64  `json:"message_revision"`
	ButtonID        string `json:"button_id"`
}

type CallbackReceipt struct {
	CallbackRequest
	EventID      string    `json:"event_id"`
	DeliveryID   string    `json:"delivery_id"`
	CallbackData string    `json:"callback_data"`
	CreatedAt    time.Time `json:"created_at"`
}

// 事件和投递 ID 属于外层信封，来源身份只进入应用事件，不进入点击回执。
type callbackDeliveryEvent struct {
	Type string `json:"type"`
	CallbackRequest
	CallbackData    string    `json:"callback_data"`
	AdministratorID string    `json:"administrator_id"`
	DeviceID        string    `json:"device_id"`
	CreatedAt       time.Time `json:"created_at"`
}
