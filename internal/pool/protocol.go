package pool

import (
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

// Worker protocol message types.
const (
	TypeWelcome           = "welcome"
	TypeConfig            = "config"
	TypeHello             = "hello"
	TypeHeartbeat         = "heartbeat"
	TypeHeartbeatAck      = "heartbeat_ack"
	TypeJobOffer          = "job_offer"
	TypeJobCommit         = "job_commit"
	TypeJobAccept         = "job_accept"
	TypeJobReject         = "job_reject"
	TypeJobStarted        = "job_started"
	TypeJobSent           = "job_sent"
	TypeJobFailed         = "job_failed"
	TypeJobDelivered      = "job_delivered"
	TypeJobDeliveryFailed = "job_delivery_failed"
	TypeDisconnected      = "disconnected" // internal waiter event
)

// Timing defaults. Tests may override the Manager fields.
const (
	DefaultHeartbeatInterval = 15 * time.Second
	DefaultOfflineAfter      = 30 * time.Second
	DefaultAcceptTimeout     = 4 * time.Second
	DefaultResultTimeout     = 12 * time.Second
	DefaultDispatchMax       = 28 * time.Second
	defaultStaleCheckEvery   = 2 * time.Second
	defaultExpireEvery       = 20 * time.Second
)

// Outcome is the terminal (or ambiguous) result of a dispatch goroutine.
type Outcome struct {
	Status      string // "sent", "failed", "pending"
	FailureCode string
}

const (
	OutcomeSent    = "sent"
	OutcomeFailed  = "failed"
	OutcomePending = "pending"
)

// DispatchRequest is one rendered SMS job offered to the pool.
type DispatchRequest struct {
	JobID     string
	AppID     int64
	Recipient string
	Body      string // rendered SMS text; never logged
	ExpiresAt int64  // epoch milliseconds
}

type workerMsg struct {
	Type           string            `json:"type"`
	AppVersion     string            `json:"app_version,omitempty"`
	AndroidVersion string            `json:"android_version,omitempty"`
	Model          string            `json:"model,omitempty"`
	BatteryLevel   *int              `json:"battery_level,omitempty"`
	IsCharging     *bool             `json:"is_charging,omitempty"`
	Sims           []store.SimReport `json:"sims,omitempty"`
	JobID          string            `json:"job_id,omitempty"`
	AttemptID      string            `json:"attempt_id,omitempty"`
	Reason         string            `json:"reason,omitempty"`
	ResultCode     *int              `json:"result_code,omitempty"`
	ReceiptCode    *int              `json:"receipt_code,omitempty"`
}

type welcomeMsg struct {
	Type                     string `json:"type"`
	DeviceID                 int64  `json:"device_id"`
	HeartbeatIntervalSeconds int    `json:"heartbeat_interval_seconds"`
	OfflineAfterSeconds      int    `json:"offline_after_seconds"`
	ServerTime               int64  `json:"server_time"`
}

type simConfig struct {
	Slot               int  `json:"slot"`
	Active             bool `json:"active"`
	DailyLimit         int  `json:"daily_limit"`
	MinIntervalSeconds int  `json:"min_interval_seconds"`
}

type configMsg struct {
	Type                     string      `json:"type"`
	HeartbeatIntervalSeconds int         `json:"heartbeat_interval_seconds"`
	OfflineAfterSeconds      int         `json:"offline_after_seconds"`
	ServerTime               int64       `json:"server_time"`
	Sims                     []simConfig `json:"sims"`
}

type heartbeatAckMsg struct {
	Type       string `json:"type"`
	ServerTime int64  `json:"server_time"`
}

type jobOfferMsg struct {
	Type      string `json:"type"`
	JobID     string `json:"job_id"`
	AttemptID string `json:"attempt_id"`
	SimID     int64  `json:"sim_id"`
	Slot      int    `json:"slot"`
	Phone     string `json:"phone"`
	Body      string `json:"body"`
	ExpiresAt int64  `json:"expires_at"`
}

type jobCommitMsg struct {
	Type      string `json:"type"`
	JobID     string `json:"job_id"`
	AttemptID string `json:"attempt_id"`
}
