// Package service implements the OTP business rules on top of the store and a
// job dispatcher. HTTP handlers stay thin and call these methods.
package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/pool"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

// Dispatcher hands a rendered SMS job to the device pool.
type Dispatcher interface {
	Dispatch(req pool.DispatchRequest) <-chan pool.Outcome
}

// Service holds OTP send/verify orchestration.
type Service struct {
	st     *store.Store
	disp   Dispatcher
	secret []byte
	now    func() time.Time

	sendMu   sync.Mutex
	verifyMu sync.Mutex

	apiWait time.Duration
}

const (
	maxIdempotencyKeyLen = 128
	maxReferenceLen      = 140
	defaultAPIWait       = 18 * time.Second
)

// New creates the OTP service. secret keys the OTP HMAC and ciphertext.
func New(st *store.Store, disp Dispatcher, secret []byte) *Service {
	return &Service{st: st, disp: disp, secret: secret, now: time.Now, apiWait: defaultAPIWait}
}

// SetAPIWait overrides how long send waits for a sent/failed outcome before
// returning 202 pending. Intended for tests and tuning.
func (s *Service) SetAPIWait(d time.Duration) { s.apiWait = d }

// Error is a typed API error with an HTTP status and machine code.
type Error struct {
	Status            int
	Code              string
	Message           string
	RetryAfter        int
	AttemptsRemaining *int
	FailureCode       string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errBad(code, msg string) *Error { return &Error{Status: 400, Code: code, Message: msg} }
func errInternal(msg string) *Error  { return &Error{Status: 500, Code: "internal_error", Message: msg} }

// SendInput is the validated request from an authenticated app.
type SendInput struct {
	App            store.App
	Phone          string
	Purpose        string
	Reference      string
	IdempotencyKey string
}

// SendResult is returned for both new and replayed idempotent requests.
type SendResult struct {
	RequestID        string
	Status           string // "sent" | "pending"
	ExpiresInSeconds int
	Replay           bool
}

func fingerprint(phone, purpose string) string {
	h := sha256.Sum256([]byte(phone + "|" + purpose))
	return hex.EncodeToString(h[:])
}

func secondsUntil(expiresAt int64, nowMs int64) int {
	diff := expiresAt - nowMs
	if diff <= 0 {
		return 0
	}
	return int((diff + 999) / 1000)
}

func internalErr(err error) *Error {
	return &Error{Status: 500, Code: "internal_error", Message: "error interno; intenta de nuevo"}
}

// Send validates limits and idempotency, creates the OTP + job, dispatches and
// waits for the dispatch outcome.
func (s *Service) Send(ctx context.Context, in SendInput) (SendResult, *Error) {
	app := in.App
	if !app.IsActive {
		return SendResult{}, &Error{Status: 403, Code: "app_inactive", Message: "la app está desactivada"}
	}
	if in.IdempotencyKey == "" || len(in.IdempotencyKey) > maxIdempotencyKeyLen {
		return SendResult{}, errBad("invalid_idempotency_key", "Idempotency-Key es obligatorio (máx. 128 caracteres)")
	}
	purpose := strings.TrimSpace(in.Purpose)
	if !otp.ValidPurpose(purpose) {
		return SendResult{}, errBad("invalid_purpose", "purpose debe ser un slug (a-z, 0-9, _ o -)")
	}
	reference := strings.TrimSpace(in.Reference)
	if len(reference) > maxReferenceLen {
		return SendResult{}, errBad("invalid_reference", "reference no puede superar 140 caracteres")
	}
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		return SendResult{}, internalErr(err)
	}
	phone, err := otp.NormalizePhone(in.Phone)
	if err != nil {
		return SendResult{}, errBad("invalid_phone", "teléfono inválido; usa formato E.164 (+5355550000)")
	}
	reqHash := fingerprint(phone, purpose)

	// Idempotency replay happens after syntactic validation but before mutable
	// policy checks (allowed_prefixes, cooldown, quotas): a later admin change
	// must not break a previously accepted Idempotency-Key.
	if res, e := s.replayIfExists(ctx, app.ID, in.IdempotencyKey, reqHash, s.now()); res != nil || e != nil {
		return derefResult(res), e
	}

	s.sendMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.sendMu.Unlock()
		}
	}()

	// Re-check under the lock to make concurrent retries single-send.
	if res, e := s.replayIfExists(ctx, app.ID, in.IdempotencyKey, reqHash, s.now()); res != nil || e != nil {
		return derefResult(res), e
	}
	settings, err = s.st.GetSettings(ctx)
	if err != nil {
		return SendResult{}, internalErr(err)
	}
	if !otp.AllowedByPrefixes(phone, settings.PrefixList()) {
		return SendResult{}, errBad("disallowed_prefix", "prefijo no permitido; permitidos: "+settings.AllowedPrefixes)
	}
	if !settings.SendingEnabled {
		return SendResult{}, &Error{Status: 503, Code: "sending_disabled", Message: "el envío está desactivado en el panel de control"}
	}

	tpl, err := s.st.GetTemplateByPurpose(ctx, app.ID, purpose)
	if errors.Is(err, store.ErrNotFound) {
		return SendResult{}, errBad("unknown_purpose", "no existe una plantilla activa para ese purpose")
	}
	if err != nil {
		return SendResult{}, internalErr(err)
	}

	now := s.now()
	nowMs := now.UnixMilli()
	start, end := settings.DayBounds(now)

	// Recipient protection (global across apps).
	if settings.ResendCooldownSeconds > 0 {
		last, err := s.st.LastOTPRequestTime(ctx, phone)
		if err != nil {
			return SendResult{}, internalErr(err)
		}
		if last > 0 {
			elapsed := nowMs - last
			cooldownMs := int64(settings.ResendCooldownSeconds) * 1000
			if elapsed < cooldownMs {
				retry := int(math.Ceil(float64(cooldownMs-elapsed) / 1000))
				if retry < 1 {
					retry = 1
				}
				return SendResult{}, &Error{
					Status: 429, Code: "cooldown", RetryAfter: retry,
					Message: fmt.Sprintf("espera %d s antes de reenviar a este número", retry),
				}
			}
		}
	}
	if settings.MaxOTPPerRecipientPerDay > 0 {
		n, err := s.st.CountOTPRequestsByPhoneInRange(ctx, phone, start, end)
		if err != nil {
			return SendResult{}, internalErr(err)
		}
		if n >= settings.MaxOTPPerRecipientPerDay {
			return SendResult{}, &Error{Status: 429, Code: "recipient_daily_limit", Message: "el destinatario alcanzó el máximo de OTP por hoy"}
		}
	}

	// Quotas and budgets reserve capacity under sendMu while the job is still
	// queued, so concurrent requests cannot overshoot before sent_at is set.
	var appUsage, globalUsage store.UsageSummary
	if app.DailySMSLimit > 0 || app.DailyBudgetCUP > 0 {
		appUsage, err = s.st.UsageInRange(ctx, app.ID, start, end)
		if err != nil {
			return SendResult{}, internalErr(err)
		}
	}
	if settings.GlobalDailySMSLimit > 0 || settings.GlobalDailyBudgetCUP > 0 {
		globalUsage, err = s.st.UsageInRange(ctx, 0, start, end)
		if err != nil {
			return SendResult{}, internalErr(err)
		}
	}
	if app.DailySMSLimit > 0 && appUsage.Sent+appUsage.Queued >= app.DailySMSLimit {
		return SendResult{}, &Error{Status: 429, Code: "app_daily_limit", Message: "la app alcanzó su cuota diaria de SMS"}
	}
	if settings.GlobalDailySMSLimit > 0 && globalUsage.Sent+globalUsage.Queued >= settings.GlobalDailySMSLimit {
		return SendResult{}, &Error{Status: 429, Code: "global_daily_limit", Message: "se alcanzó el límite diario global de SMS"}
	}
	if app.DailyBudgetCUP > 0 || settings.GlobalDailyBudgetCUP > 0 {
		maxCost, err := s.st.MaxEffectiveSMSCostForApp(ctx, settings, app.ID)
		if err != nil {
			return SendResult{}, internalErr(err)
		}
		if app.DailyBudgetCUP > 0 {
			projected := appUsage.CostCUP + float64(appUsage.Queued+1)*maxCost
			if projected > app.DailyBudgetCUP+1e-9 {
				return SendResult{}, &Error{Status: 429, Code: "app_budget_exceeded", Message: "la app alcanzó su presupuesto diario"}
			}
		}
		if settings.GlobalDailyBudgetCUP > 0 {
			projected := globalUsage.CostCUP + float64(globalUsage.Queued+1)*maxCost
			if projected > settings.GlobalDailyBudgetCUP+1e-9 {
				return SendResult{}, &Error{Status: 429, Code: "global_budget_exceeded", Message: "se alcanzó el presupuesto diario global"}
			}
		}
	}

	digits := settings.OTPCodeDigits
	ttl := settings.EffectiveTTL(&app)
	maxAttempts := settings.EffectiveMaxAttempts(&app)
	code, err := otp.GenerateCode(digits)
	if err != nil {
		return SendResult{}, internalErr(err)
	}
	// TTL is validated as whole minutes, so the {minutes} text is exact.
	minutes := ttl / 60
	body, err := otp.RenderTemplate(tpl.Body, code, minutes)
	if err != nil {
		return SendResult{}, &Error{Status: 500, Code: "template_invalid", Message: "la plantilla no produce un SMS válido: " + err.Error()}
	}
	otpID := otp.NewID("otp")
	jobID := otp.NewID("job")
	codeHash := otp.HashCode(s.secret, otpID, code)
	sealed, err := otp.SealCode(s.secret, otpID, code)
	if err != nil {
		return SendResult{}, internalErr(err)
	}
	expiresAt := nowMs + int64(ttl)*1000
	tplID := tpl.ID
	req := &store.OTPRequest{
		ID: otpID, AppID: app.ID, Phone: phone, Purpose: purpose, TemplateID: &tplID,
		Reference: reference, IdempotencyKey: in.IdempotencyKey, RequestHash: reqHash,
		CodeDigits: digits, CodeHash: codeHash, CodeCiphertext: &sealed,
		MaxAttempts: maxAttempts, Status: "pending", ExpiresAt: expiresAt,
	}
	job := &store.SMSJob{ID: jobID, OTPRequestID: otpID, AppID: app.ID, Recipient: phone, Status: "queued"}
	if err := s.st.InsertOTPAndJob(ctx, req, job); err != nil {
		// A concurrent duplicate can only happen across processes; re-check idempotency.
		if res, e := s.replayIfExists(ctx, app.ID, in.IdempotencyKey, reqHash, s.now()); res != nil || e != nil {
			return derefResult(res), e
		}
		return SendResult{}, internalErr(err)
	}

	// Dispatch outside the lock so other apps can create requests while we wait.
	locked = false
	s.sendMu.Unlock()

	ch := s.disp.Dispatch(pool.DispatchRequest{
		JobID: jobID, AppID: app.ID, Recipient: phone, Body: body, ExpiresAt: expiresAt,
	})
	wait := s.apiWait
	if remaining := time.Until(time.UnixMilli(expiresAt)); remaining < wait {
		wait = remaining
	}
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case out := <-ch:
		switch out.Status {
		case pool.OutcomeSent:
			return SendResult{RequestID: otpID, Status: "sent", ExpiresInSeconds: secondsUntil(expiresAt, s.now().UnixMilli())}, nil
		case pool.OutcomePending:
			return SendResult{RequestID: otpID, Status: "pending", ExpiresInSeconds: secondsUntil(expiresAt, s.now().UnixMilli())}, nil
		default:
			if out.FailureCode == "no_device" {
				return SendResult{}, &Error{Status: 503, Code: "no_device", FailureCode: out.FailureCode, Message: "no hay teléfonos disponibles para enviar; usa una nueva Idempotency-Key para reintentar"}
			}
			if out.FailureCode == "sending_disabled" {
				return SendResult{}, &Error{Status: 503, Code: "sending_disabled", FailureCode: out.FailureCode, Message: "el envío fue desactivado en el panel; usa una nueva Idempotency-Key para reintentar"}
			}
			return SendResult{}, &Error{Status: 502, Code: "send_failed", FailureCode: out.FailureCode, Message: "no se pudo enviar el SMS (" + out.FailureCode + "); usa una nueva Idempotency-Key para reintentar"}
		}
	case <-timer.C:
		return SendResult{RequestID: otpID, Status: "pending", ExpiresInSeconds: secondsUntil(expiresAt, s.now().UnixMilli())}, nil
	case <-ctx.Done():
		// The dispatch goroutine continues; the client can poll by request id.
		return SendResult{RequestID: otpID, Status: "pending", ExpiresInSeconds: secondsUntil(expiresAt, s.now().UnixMilli())}, nil
	}
}

func derefResult(r *SendResult) SendResult {
	if r == nil {
		return SendResult{}
	}
	return *r
}

// replayIfExists returns a result/error for an existing idempotency key, or
// (nil, nil) when the key is new.
func (s *Service) replayIfExists(ctx context.Context, appID int64, key, reqHash string, now time.Time) (*SendResult, *Error) {
	o, j, err := s.st.GetOTPByIdempotencyKey(ctx, appID, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, internalErr(err)
	}
	if o.RequestHash != reqHash {
		return nil, &Error{Status: 409, Code: "idempotency_conflict", Message: "esa Idempotency-Key ya se usó con otro teléfono o purpose"}
	}
	nowMs := now.UnixMilli()
	expiresIn := secondsUntil(o.ExpiresAt, nowMs)
	switch j.Status {
	case "sent", "delivered":
		return &SendResult{RequestID: o.ID, Status: "sent", ExpiresInSeconds: expiresIn, Replay: true}, nil
	case "failed":
		if j.SentAt == nil {
			fc := ""
			if j.FailureCode != nil {
				fc = *j.FailureCode
			}
			if fc == "no_device" {
				return nil, &Error{Status: 503, Code: "no_device", FailureCode: fc, Message: "no hay teléfonos disponibles para enviar; usa una nueva Idempotency-Key para reintentar"}
			}
			if fc == "sending_disabled" {
				return nil, &Error{Status: 503, Code: "sending_disabled", FailureCode: fc, Message: "el envío fue desactivado en el panel; usa una nueva Idempotency-Key para reintentar"}
			}
			return nil, &Error{Status: 502, Code: "send_failed", FailureCode: fc, Message: "el envío falló (" + fc + "); usa una nueva Idempotency-Key para reintentar"}
		}
		// Delivery failed after the SMS was sent; the original send succeeded.
		return &SendResult{RequestID: o.ID, Status: "sent", ExpiresInSeconds: expiresIn, Replay: true}, nil
	default: // queued
		if o.Status == "failed" || nowMs >= o.ExpiresAt {
			return nil, &Error{Status: 502, Code: "send_failed", FailureCode: "expired", Message: "la solicitud expiró antes de enviarse; usa una nueva Idempotency-Key"}
		}
		return &SendResult{RequestID: o.ID, Status: "pending", ExpiresInSeconds: expiresIn, Replay: true}, nil
	}
}

// VerifyInput is passed to Verify.
type VerifyInput struct {
	App       store.App
	RequestID string
	Code      string
}

// VerifyResult is returned on a valid code.
type VerifyResult struct {
	Verified     bool
	RequestID    string
	AlreadyValid bool
}

// Verify checks an OTP code with expiry, single-use and attempt limits.
func (s *Service) Verify(ctx context.Context, in VerifyInput) (VerifyResult, *Error) {
	reqID := strings.TrimSpace(in.RequestID)
	code := strings.TrimSpace(in.Code)
	if reqID == "" {
		return VerifyResult{}, &Error{Status: 404, Code: "request_not_found", Message: "solicitud no encontrada"}
	}
	s.verifyMu.Lock()
	defer s.verifyMu.Unlock()

	o, err := s.st.GetOTPRequestForApp(ctx, reqID, in.App.ID)
	if errors.Is(err, store.ErrNotFound) {
		return VerifyResult{}, &Error{Status: 404, Code: "request_not_found", Message: "solicitud no encontrada"}
	}
	if err != nil {
		return VerifyResult{}, internalErr(err)
	}
	nowMs := s.now().UnixMilli()
	switch o.Status {
	case "verified":
		return VerifyResult{Verified: true, RequestID: o.ID, AlreadyValid: true}, nil
	case "locked":
		return VerifyResult{}, &Error{Status: 429, Code: "too_many_attempts", Message: "se alcanzó el máximo de intentos; solicita un nuevo código"}
	case "failed":
		return VerifyResult{}, &Error{Status: 409, Code: "otp_unavailable", Message: "el OTP no tiene un SMS enviado"}
	case "expired":
		return VerifyResult{}, &Error{Status: 410, Code: "otp_expired", Message: "el código expiró"}
	}
	if nowMs >= o.ExpiresAt {
		_ = s.st.SetOTPStatusAndClear(ctx, o.ID, "expired", nowMs)
		return VerifyResult{}, &Error{Status: 410, Code: "otp_expired", Message: "el código expiró"}
	}
	expected := otp.HashCode(s.secret, o.ID, code)
	if otp.ConstantTimeEqual(expected, o.CodeHash) {
		changed, err := s.st.MarkOTPVerified(ctx, o.ID, nowMs)
		if err != nil {
			return VerifyResult{}, internalErr(err)
		}
		if changed {
			// If the SMS was sent but its SENT event was lost, verifying the code
			// proves delivery; reconcile the still-queued job/cost immediately.
			_ = s.st.ReconcileVerifiedQueuedJobs(ctx, nowMs)
			return VerifyResult{Verified: true, RequestID: o.ID}, nil
		}
		cur, err := s.st.GetOTPRequest(ctx, o.ID)
		if err == nil && cur.Status == "verified" {
			return VerifyResult{Verified: true, RequestID: o.ID, AlreadyValid: true}, nil
		}
		if err == nil && cur.Status == "expired" {
			return VerifyResult{}, &Error{Status: 410, Code: "otp_expired", Message: "el código expiró"}
		}
		if err == nil && cur.Status == "locked" {
			return VerifyResult{}, &Error{Status: 429, Code: "too_many_attempts", Message: "se alcanzó el máximo de intentos; solicita un nuevo código"}
		}
		return VerifyResult{}, &Error{Status: 409, Code: "otp_unavailable", Message: "el OTP no está disponible"}
	}

	updated, err := s.st.RecordFailedOTPAttempt(ctx, o.ID, nowMs)
	if err != nil {
		return VerifyResult{}, internalErr(err)
	}
	if updated.Status == "locked" {
		return VerifyResult{}, &Error{Status: 429, Code: "too_many_attempts", Message: "código incorrecto; se alcanzó el máximo de intentos"}
	}
	remaining := updated.MaxAttempts - updated.Attempts
	if remaining < 0 {
		remaining = 0
	}
	return VerifyResult{}, &Error{
		Status: 400, Code: "invalid_code", Message: "código incorrecto",
		AttemptsRemaining: &remaining,
	}
}

// RequestStatus is the pollable state of one OTP request.
type RequestStatus struct {
	RequestID        string `json:"request_id"`
	Status           string `json:"status"`      // pending | verified | expired | locked | failed
	SendStatus       string `json:"send_status"` // queued | sent | delivered | failed
	Purpose          string `json:"purpose"`
	Verified         bool   `json:"verified"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
}

// GetRequestStatus returns the OTP and job status for an app's request.
func (s *Service) GetRequestStatus(ctx context.Context, appID int64, requestID string) (RequestStatus, *Error) {
	o, err := s.st.GetOTPRequestForApp(ctx, requestID, appID)
	if errors.Is(err, store.ErrNotFound) {
		return RequestStatus{}, &Error{Status: 404, Code: "request_not_found", Message: "solicitud no encontrada"}
	}
	if err != nil {
		return RequestStatus{}, internalErr(err)
	}
	j, err := s.st.GetJobByRequestID(ctx, o.ID)
	if err != nil {
		return RequestStatus{}, internalErr(err)
	}
	nowMs := s.now().UnixMilli()
	if o.Status == "pending" && nowMs >= o.ExpiresAt {
		// Reflect expiry in the response; the background ticker persists it.
		o.Status = "expired"
	}
	return RequestStatus{
		RequestID:        o.ID,
		Status:           o.Status,
		SendStatus:       j.Status,
		Purpose:          o.Purpose,
		Verified:         o.Status == "verified",
		ExpiresInSeconds: secondsUntil(o.ExpiresAt, nowMs),
	}, nil
}
