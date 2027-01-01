package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// OTPRequest is a verification session.
type OTPRequest struct {
	ID             string  `json:"id"`
	AppID          int64   `json:"app_id"`
	Phone          string  `json:"phone"`
	Purpose        string  `json:"purpose"`
	TemplateID     *int64  `json:"template_id"`
	Reference      string  `json:"reference"`
	IdempotencyKey string  `json:"-"`
	RequestHash    string  `json:"-"`
	CodeDigits     int     `json:"-"`
	CodeHash       string  `json:"-"`
	CodeCiphertext *string `json:"-"`
	MaxAttempts    int     `json:"max_attempts"`
	Attempts       int     `json:"attempts"`
	Status         string  `json:"status"`
	ExpiresAt      int64   `json:"expires_at"`
	VerifiedAt     *int64  `json:"verified_at"`
	CreatedAt      int64   `json:"created_at"`
	UpdatedAt      int64   `json:"updated_at"`
}

// SMSJob is the delivery job for one OTP request.
type SMSJob struct {
	ID           string   `json:"id"`
	OTPRequestID string   `json:"otp_request_id"`
	AppID        int64    `json:"app_id"`
	Recipient    string   `json:"recipient"`
	Status       string   `json:"status"`
	SimID        *int64   `json:"sim_id"`
	DeviceID     *int64   `json:"device_id"`
	IsFallback   bool     `json:"is_fallback"`
	CostSaldo    *float64 `json:"cost_saldo"`
	CostCUP      *float64 `json:"cost_cup"`
	FailureStage *string  `json:"failure_stage"`
	FailureCode  *string  `json:"failure_code"`
	SentAt       *int64   `json:"sent_at"`
	DeliveredAt  *int64   `json:"delivered_at"`
	FailedAt     *int64   `json:"failed_at"`
	CreatedAt    int64    `json:"created_at"`
	UpdatedAt    int64    `json:"updated_at"`
}

// SMSAttempt is one assignment of a job to a SIM/device.
type SMSAttempt struct {
	ID                 string  `json:"id"`
	JobID              string  `json:"job_id"`
	AttemptNo          int     `json:"attempt_no"`
	SimID              int64   `json:"sim_id"`
	DeviceID           int64   `json:"device_id"`
	Status             string  `json:"status"`
	ErrorCode          *string `json:"error_code"`
	SentResultCode     *int    `json:"sent_result_code"`
	DeliveryResultCode *int    `json:"delivery_result_code"`
	CreatedAt          int64   `json:"created_at"`
	AcceptedAt         *int64  `json:"accepted_at"`
	CommittedAt        *int64  `json:"committed_at"`
	StartedAt          *int64  `json:"started_at"`
	FinishedAt         *int64  `json:"finished_at"`
}

func scanOTP(row interface{ Scan(...any) error }) (OTPRequest, error) {
	var o OTPRequest
	var tmpl sql.NullInt64
	var cipher sql.NullString
	var verified sql.NullInt64
	err := row.Scan(&o.ID, &o.AppID, &o.Phone, &o.Purpose, &tmpl, &o.Reference, &o.IdempotencyKey,
		&o.RequestHash, &o.CodeDigits, &o.CodeHash, &cipher, &o.MaxAttempts, &o.Attempts, &o.Status,
		&o.ExpiresAt, &verified, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return o, err
	}
	if tmpl.Valid {
		v := tmpl.Int64
		o.TemplateID = &v
	}
	if cipher.Valid {
		v := cipher.String
		o.CodeCiphertext = &v
	}
	if verified.Valid {
		v := verified.Int64
		o.VerifiedAt = &v
	}
	return o, nil
}

const otpColumns = `id, app_id, phone, purpose, template_id, reference, idempotency_key,
	request_hash, code_digits, code_hash, code_ciphertext, max_attempts, attempts, status,
	expires_at, verified_at, created_at, updated_at`

// InsertOTPAndJob creates the OTP request and its job atomically.
func (s *Store) InsertOTPAndJob(ctx context.Context, o *OTPRequest, j *SMSJob) error {
	now := s.nowMs()
	if o.CreatedAt == 0 {
		o.CreatedAt = now
	}
	if o.UpdatedAt == 0 {
		o.UpdatedAt = now
	}
	if j.CreatedAt == 0 {
		j.CreatedAt = now
	}
	if j.UpdatedAt == 0 {
		j.UpdatedAt = now
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO otp_requests
			(id, app_id, phone, purpose, template_id, reference, idempotency_key, request_hash,
			 code_digits, code_hash, code_ciphertext, max_attempts, attempts, status,
			 expires_at, verified_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, NULL, ?, ?)`,
			o.ID, o.AppID, o.Phone, o.Purpose, nullableInt(o.TemplateID), o.Reference, o.IdempotencyKey,
			o.RequestHash, o.CodeDigits, o.CodeHash, nullableString(o.CodeCiphertext), o.MaxAttempts,
			o.Status, o.ExpiresAt, o.CreatedAt, o.UpdatedAt)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sms_jobs
			(id, otp_request_id, app_id, recipient, status, is_fallback, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'queued', 0, ?, ?)`,
			j.ID, j.OTPRequestID, j.AppID, j.Recipient, j.CreatedAt, j.UpdatedAt)
		return err
	})
}

// GetOTPRequest loads an OTP request.
func (s *Store) GetOTPRequest(ctx context.Context, id string) (OTPRequest, error) {
	o, err := scanOTP(s.db.QueryRowContext(ctx, `SELECT `+otpColumns+` FROM otp_requests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return OTPRequest{}, ErrNotFound
	}
	return o, err
}

// GetOTPRequestForApp loads an OTP request scoped to an app.
func (s *Store) GetOTPRequestForApp(ctx context.Context, id string, appID int64) (OTPRequest, error) {
	o, err := scanOTP(s.db.QueryRowContext(ctx, `SELECT `+otpColumns+` FROM otp_requests WHERE id = ? AND app_id = ?`, id, appID))
	if errors.Is(err, sql.ErrNoRows) {
		return OTPRequest{}, ErrNotFound
	}
	return o, err
}

// GetOTPByIdempotencyKey returns an existing request/job for an app and key.
func (s *Store) GetOTPByIdempotencyKey(ctx context.Context, appID int64, key string) (OTPRequest, SMSJob, error) {
	o, err := scanOTP(s.db.QueryRowContext(ctx, `SELECT `+otpColumns+` FROM otp_requests WHERE app_id = ? AND idempotency_key = ?`, appID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return OTPRequest{}, SMSJob{}, ErrNotFound
	}
	if err != nil {
		return OTPRequest{}, SMSJob{}, err
	}
	j, err := s.GetJobByRequestID(ctx, o.ID)
	return o, j, err
}

// MarkOTPVerified marks a pending OTP as verified and wipes the ciphertext.
func (s *Store) MarkOTPVerified(ctx context.Context, id string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE otp_requests SET status = 'verified', verified_at = ?, code_ciphertext = NULL, code_hash = '', updated_at = ?
		WHERE id = ? AND status = 'pending'`, now, now, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RecordFailedOTPAttempt increments attempts and locks at max_attempts,
// clearing the ciphertext while locked. It returns the updated request.
func (s *Store) RecordFailedOTPAttempt(ctx context.Context, id string, now int64) (OTPRequest, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE otp_requests SET
		attempts = attempts + 1,
		status = CASE WHEN attempts + 1 >= max_attempts THEN 'locked' ELSE status END,
		code_ciphertext = CASE WHEN attempts + 1 >= max_attempts THEN NULL ELSE code_ciphertext END,
		code_hash = CASE WHEN attempts + 1 >= max_attempts THEN '' ELSE code_hash END,
		updated_at = ?
		WHERE id = ? AND status = 'pending'`, now, id)
	if err != nil {
		return OTPRequest{}, err
	}
	return s.GetOTPRequest(ctx, id)
}

// SetOTPStatusAndClear updates status for a request and clears ciphertext.
func (s *Store) SetOTPStatusAndClear(ctx context.Context, id, status string, now int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE otp_requests SET status = ?, code_ciphertext = NULL, code_hash = '', updated_at = ?
		WHERE id = ? AND status IN ('pending')`, status, now, id)
	return err
}

func scanJob(row interface{ Scan(...any) error }) (SMSJob, error) {
	var j SMSJob
	var simID, deviceID, sentAt, deliveredAt, failedAt sql.NullInt64
	var fallback int
	var costSaldo, costCUP sql.NullFloat64
	var failureStage, failureCode sql.NullString
	err := row.Scan(&j.ID, &j.OTPRequestID, &j.AppID, &j.Recipient, &j.Status, &simID, &deviceID,
		&fallback, &costSaldo, &costCUP, &failureStage, &failureCode, &sentAt, &deliveredAt, &failedAt,
		&j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return j, err
	}
	j.IsFallback = fallback != 0
	if simID.Valid {
		v := simID.Int64
		j.SimID = &v
	}
	if deviceID.Valid {
		v := deviceID.Int64
		j.DeviceID = &v
	}
	if costSaldo.Valid {
		v := costSaldo.Float64
		j.CostSaldo = &v
	}
	if costCUP.Valid {
		v := costCUP.Float64
		j.CostCUP = &v
	}
	if failureStage.Valid {
		v := failureStage.String
		j.FailureStage = &v
	}
	if failureCode.Valid {
		v := failureCode.String
		j.FailureCode = &v
	}
	if sentAt.Valid {
		v := sentAt.Int64
		j.SentAt = &v
	}
	if deliveredAt.Valid {
		v := deliveredAt.Int64
		j.DeliveredAt = &v
	}
	if failedAt.Valid {
		v := failedAt.Int64
		j.FailedAt = &v
	}
	return j, nil
}

const jobColumns = `id, otp_request_id, app_id, recipient, status, sim_id, device_id, is_fallback,
	cost_saldo, cost_cup, failure_stage, failure_code, sent_at, delivered_at, failed_at, created_at, updated_at`

// GetJobByRequestID loads the job for an OTP request.
func (s *Store) GetJobByRequestID(ctx context.Context, requestID string) (SMSJob, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM sms_jobs WHERE otp_request_id = ?`, requestID))
	if errors.Is(err, sql.ErrNoRows) {
		return SMSJob{}, ErrNotFound
	}
	return j, err
}

// GetJob loads a job by id.
func (s *Store) GetJob(ctx context.Context, id string) (SMSJob, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM sms_jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return SMSJob{}, ErrNotFound
	}
	return j, err
}

// CreateAttempt inserts a new attempt with the next attempt number and sets
// its CreatedAt. ID is generated when empty.
func (s *Store) CreateAttempt(ctx context.Context, a *SMSAttempt) error {
	if a.ID == "" {
		a.ID = newAttemptID()
	}
	now := s.nowMs()
	a.CreatedAt = now
	a.Status = "offered"
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var maxNo sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(attempt_no) FROM sms_attempts WHERE job_id = ?`, a.JobID).Scan(&maxNo); err != nil {
			return err
		}
		a.AttemptNo = int(maxNo.Int64) + 1
		_, err := tx.ExecContext(ctx, `INSERT INTO sms_attempts (id, job_id, attempt_no, sim_id, device_id, status, created_at)
			VALUES (?, ?, ?, ?, ?, 'offered', ?)`, a.ID, a.JobID, a.AttemptNo, a.SimID, a.DeviceID, now)
		return err
	})
}

func scanAttempt(row interface{ Scan(...any) error }) (SMSAttempt, error) {
	var a SMSAttempt
	var errCode sql.NullString
	var sentCode, deliveryCode sql.NullInt64
	var acceptedAt, committedAt, startedAt, finishedAt sql.NullInt64
	err := row.Scan(&a.ID, &a.JobID, &a.AttemptNo, &a.SimID, &a.DeviceID, &a.Status, &errCode,
		&sentCode, &deliveryCode, &a.CreatedAt, &acceptedAt, &committedAt, &startedAt, &finishedAt)
	if err != nil {
		return a, err
	}
	if errCode.Valid {
		v := errCode.String
		a.ErrorCode = &v
	}
	if sentCode.Valid {
		v := int(sentCode.Int64)
		a.SentResultCode = &v
	}
	if deliveryCode.Valid {
		v := int(deliveryCode.Int64)
		a.DeliveryResultCode = &v
	}
	if acceptedAt.Valid {
		v := acceptedAt.Int64
		a.AcceptedAt = &v
	}
	if committedAt.Valid {
		v := committedAt.Int64
		a.CommittedAt = &v
	}
	if startedAt.Valid {
		v := startedAt.Int64
		a.StartedAt = &v
	}
	if finishedAt.Valid {
		v := finishedAt.Int64
		a.FinishedAt = &v
	}
	return a, nil
}

const attemptColumns = `id, job_id, attempt_no, sim_id, device_id, status, error_code, sent_result_code,
	delivery_result_code, created_at, accepted_at, committed_at, started_at, finished_at`

// GetAttempt loads an attempt by id.
func (s *Store) GetAttempt(ctx context.Context, id string) (SMSAttempt, error) {
	a, err := scanAttempt(s.db.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM sms_attempts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return SMSAttempt{}, ErrNotFound
	}
	return a, err
}

// ListAttemptsByJob returns attempts ordered by attempt number.
func (s *Store) ListAttemptsByJob(ctx context.Context, jobID string) ([]SMSAttempt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+attemptColumns+` FROM sms_attempts WHERE job_id = ? ORDER BY attempt_no`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SMSAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MarkAttemptAccepted transitions offered → accepted.
func (s *Store) MarkAttemptAccepted(ctx context.Context, attemptID string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET status = 'accepted', accepted_at = ? WHERE id = ? AND status = 'offered'`, now, attemptID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkAttemptCommitted transitions accepted → committed.
func (s *Store) MarkAttemptCommitted(ctx context.Context, attemptID string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET status = 'committed', committed_at = ? WHERE id = ? AND status = 'accepted'`, now, attemptID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkAttemptStarted transitions accepted/committed → started.
func (s *Store) MarkAttemptStarted(ctx context.Context, attemptID string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET status = 'started', started_at = COALESCE(started_at, ?)
		WHERE id = ? AND status IN ('accepted', 'committed', 'started')`, now, attemptID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkAttemptFailed marks a non-sent attempt as failed.
func (s *Store) MarkAttemptFailed(ctx context.Context, attemptID, code string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET status = 'failed', error_code = ?, finished_at = ?
		WHERE id = ? AND status NOT IN ('sent', 'failed')`, nullableString(&code), now, attemptID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkAttemptSent records SENT OK with the raw result code. A late SENT can
// reconcile an attempt previously closed by expiry; repeating it once already
// sent is a no-op.
func (s *Store) MarkAttemptSent(ctx context.Context, attemptID string, sentResultCode int, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET status = 'sent', sent_result_code = ?, error_code = NULL,
		started_at = COALESCE(started_at, ?), finished_at = ?
		WHERE id = ? AND status != 'sent'`, sentResultCode, now, now, attemptID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return true, nil
	}
	// Idempotent replay of an already-sent attempt: still reconcile the raw
	// SENT code if a corrected value arrives (e.g. old worker sent 0 because the
	// DELIVERED receipt beat the SENT broadcast and now replays the real code).
	_, err = s.db.ExecContext(ctx, `UPDATE sms_attempts SET sent_result_code = ?
		WHERE id = ? AND status = 'sent' AND (sent_result_code IS NULL OR sent_result_code != ?)`,
		sentResultCode, attemptID, sentResultCode)
	return false, err
}

// SetAttemptDeliveryResult stores the raw delivery receipt code.
func (s *Store) SetAttemptDeliveryResult(ctx context.Context, attemptID string, code int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET delivery_result_code = ? WHERE id = ?`, code, attemptID)
	return err
}

// MarkJobSent records a successful SENT, snapshots cost and clears the OTP
// ciphertext. A late SENT can also reconcile a job that expired while its
// committed attempt was still ambiguous. Returns false when the job is
// already sent/delivered, failed definitively, or otherwise terminal.
func (s *Store) MarkJobSent(ctx context.Context, jobID string, simID, deviceID int64, isFallback bool,
	costSaldo, costCUP float64, now int64) (bool, error) {
	var changed bool
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'sent', sim_id = ?, device_id = ?,
			is_fallback = ?, cost_saldo = ?, cost_cup = ?, sent_at = ?, failure_stage = NULL, failure_code = NULL,
			failed_at = NULL, updated_at = ?
			WHERE id = ? AND (status = 'queued' OR (status = 'failed' AND failure_stage = 'dispatch'
				AND sent_at IS NULL AND failure_code IN ('expired', 'interrupted', 'dispatch_timeout')))`,
			simID, deviceID, boolInt(isFallback), costSaldo, costCUP, now, now, jobID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return nil
		}
		changed = true
		_, err = tx.ExecContext(ctx, `UPDATE otp_requests SET code_ciphertext = NULL, updated_at = ?
			WHERE id = (SELECT otp_request_id FROM sms_jobs WHERE id = ?)`, now, jobID)
		return err
	})
	return changed, err
}

// MarkJobFailedDispatch marks a queued job failed before any SMS was sent and
// marks its OTP request failed if still pending. Idempotent.
func (s *Store) MarkJobFailedDispatch(ctx context.Context, jobID, code string, now int64) (bool, error) {
	var changed bool
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', failure_stage = 'dispatch',
			failure_code = ?, failed_at = ?, updated_at = ?
			WHERE id = ? AND status = 'queued'`, code, now, now, jobID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return nil
		}
		changed = true
		_, err = tx.ExecContext(ctx, `UPDATE otp_requests SET status = 'failed', code_ciphertext = NULL, code_hash = '', updated_at = ?
			WHERE id = (SELECT otp_request_id FROM sms_jobs WHERE id = ?) AND status = 'pending'`, now, jobID)
		return err
	})
	return changed, err
}

// MarkJobDelivered records a successful delivery receipt. Idempotent.
func (s *Store) MarkJobDelivered(ctx context.Context, jobID string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_jobs SET status = 'delivered', delivered_at = ?, updated_at = ?
		WHERE id = ? AND status = 'sent'`, now, now, jobID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkJobDeliveryFailed records a failed delivery receipt while keeping the
// sent timestamp and cost snapshot. Idempotent.
func (s *Store) MarkJobDeliveryFailed(ctx context.Context, jobID, code string, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', failure_stage = 'delivery',
		failure_code = ?, failed_at = ?, updated_at = ?
		WHERE id = ? AND status = 'sent' AND sent_at IS NOT NULL`, code, now, now, jobID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// AmbiguousAttemptGraceMs is how long a queued job with a committed/started
// attempt may stay unresolved after the OTP expires before expiry closes it.
// This gives late SENT/DELIVERED receipts time to reconcile without converting
// an ambiguous send into a definitive dispatch failure immediately.
const AmbiguousAttemptGraceMs int64 = 10 * 60 * 1000

func deliveryCodeOK(code int) bool { return code == -1 || code == 0 }

// reconcileVerifiedQueuedTx reconciles jobs whose OTP is already verified but
// whose SMS job is still queued (the worker sent the SMS and the user verified
// the code, but the SENT event was lost). The winning committed/started attempt
// proves the SMS was sent; snapshot its SIM/device and cost so the job becomes
// sent/delivered instead of later failing as expired.
func (s *Store) reconcileVerifiedQueuedTx(ctx context.Context, tx *sql.Tx, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT j.id, j.app_id, a.id, a.sim_id, a.device_id, a.delivery_result_code
		FROM sms_jobs j
		JOIN otp_requests o ON o.id = j.otp_request_id
		JOIN sms_attempts a ON a.id = (
			SELECT a2.id FROM sms_attempts a2
			WHERE a2.job_id = j.id AND a2.status IN ('committed','started')
			ORDER BY a2.attempt_no DESC LIMIT 1
		)
		WHERE j.status = 'queued' AND o.status = 'verified'`)
	if err != nil {
		return err
	}
	type row struct {
		jobID, attemptID    string
		appID, simID, devID int64
		deliveryCode        sql.NullInt64
	}
	var todo []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.jobID, &r.appID, &r.attemptID, &r.simID, &r.devID, &r.deliveryCode); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(todo) == 0 {
		return nil
	}
	var priceSaldo, priceCUP float64
	if err := tx.QueryRowContext(ctx, `SELECT sms_price_saldo, saldo_price_cup FROM settings WHERE id = 1`).Scan(&priceSaldo, &priceCUP); err != nil {
		return err
	}
	for _, r := range todo {
		var ovSaldo, ovCUP sql.NullFloat64
		if err := tx.QueryRowContext(ctx, `SELECT sms_cost_saldo_override, saldo_price_cup_override FROM sims WHERE id = ?`, r.simID).Scan(&ovSaldo, &ovCUP); err != nil {
			return err
		}
		costSaldo := priceSaldo
		if ovSaldo.Valid {
			costSaldo = ovSaldo.Float64
		}
		saldoCUP := priceCUP
		if ovCUP.Valid {
			saldoCUP = ovCUP.Float64
		}
		costSaldo = RoundMoney(costSaldo)
		costCUP := RoundMoney(costSaldo * saldoCUP)
		var titularID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT id FROM sims WHERE titular_app_id = ?), 0)`, r.appID).Scan(&titularID); err != nil {
			return err
		}
		isFallback := titularID != 0 && titularID != r.simID
		if r.deliveryCode.Valid {
			code := int(r.deliveryCode.Int64)
			if !deliveryCodeOK(code) {
				if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', sim_id = ?, device_id = ?,
					is_fallback = ?, cost_saldo = ?, cost_cup = ?, sent_at = COALESCE(sent_at, ?), delivered_at = NULL,
					failure_stage = 'delivery', failure_code = ?, failed_at = ?, updated_at = ?
					WHERE id = ? AND status = 'queued'`,
					r.simID, r.devID, boolInt(isFallback), costSaldo, costCUP, now, "delivery_failed_"+strconv.Itoa(code), now, now, r.jobID); err != nil {
					return err
				}
			} else {
				if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'delivered', sim_id = ?, device_id = ?,
					is_fallback = ?, cost_saldo = ?, cost_cup = ?, sent_at = COALESCE(sent_at, ?), delivered_at = ?,
					failure_stage = NULL, failure_code = NULL, failed_at = NULL, updated_at = ?
					WHERE id = ? AND status = 'queued'`,
					r.simID, r.devID, boolInt(isFallback), costSaldo, costCUP, now, now, now, r.jobID); err != nil {
					return err
				}
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'sent', sim_id = ?, device_id = ?,
				is_fallback = ?, cost_saldo = ?, cost_cup = ?, sent_at = COALESCE(sent_at, ?), delivered_at = NULL,
				failure_stage = NULL, failure_code = NULL, failed_at = NULL, updated_at = ?
				WHERE id = ? AND status = 'queued'`,
				r.simID, r.devID, boolInt(isFallback), costSaldo, costCUP, now, now, r.jobID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sms_attempts SET status = 'sent', started_at = COALESCE(started_at, ?),
			finished_at = ?, error_code = NULL WHERE id = ? AND status IN ('committed','started')`, now, now, r.attemptID); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileVerifiedQueuedJobs reconciles verified OTP requests whose SMS job
// is still queued. Service uses it right after a successful verification.
func (s *Store) ReconcileVerifiedQueuedJobs(ctx context.Context, now int64) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		return s.reconcileVerifiedQueuedTx(ctx, tx, now)
	})
}

// ExpireStale expires pending OTPs past their deadline and closes queued jobs
// that never reached the commit-safe ambiguous state. A job whose OTP is
// already verified is reconciled as sent/delivered. A queued job with a
// committed/started attempt is ambiguous: it is left open for
// AmbiguousAttemptGraceMs so a late SENT/DELIVERED can reconcile it; after the
// grace it fails as expired, but a still-later SENT may reconcile via
// MarkJobSent.
func (s *Store) ExpireStale(ctx context.Context, now int64) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.reconcileVerifiedQueuedTx(ctx, tx, now); err != nil {
			return err
		}
		// Pending OTPs past deadline: single deterministic terminal state (expired).
		if _, err := tx.ExecContext(ctx, `UPDATE otp_requests SET status = 'expired', code_ciphertext = NULL, code_hash = '', updated_at = ?
			WHERE status = 'pending' AND expires_at <= ?`, now, now); err != nil {
			return err
		}
		// Offered/accepted attempts never reached a queued commit: safe to close.
		if _, err := tx.ExecContext(ctx, `UPDATE sms_attempts SET status = 'failed', error_code = 'expired', finished_at = ?
			WHERE status IN ('offered','accepted')
			  AND job_id IN (SELECT j.id FROM sms_jobs j JOIN otp_requests o ON o.id = j.otp_request_id
			                 WHERE j.status = 'queued' AND o.expires_at <= ?)`, now, now); err != nil {
			return err
		}
		// Queued jobs without a committed/started attempt are not ambiguous.
		if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', failure_stage = 'dispatch',
			failure_code = 'expired', failed_at = ?, updated_at = ?
			WHERE status = 'queued'
			  AND otp_request_id IN (SELECT id FROM otp_requests WHERE expires_at <= ?)
			  AND NOT EXISTS (SELECT 1 FROM sms_attempts a WHERE a.job_id = sms_jobs.id AND a.status IN ('committed','started'))`,
			now, now, now); err != nil {
			return err
		}
		// Ambiguous committed/started jobs get a grace window after expiry.
		graceCutoff := now - AmbiguousAttemptGraceMs
		if _, err := tx.ExecContext(ctx, `UPDATE sms_attempts SET status = 'failed', error_code = 'expired', finished_at = ?
			WHERE status IN ('committed','started')
			  AND job_id IN (SELECT j.id FROM sms_jobs j JOIN otp_requests o ON o.id = j.otp_request_id
			                 WHERE j.status = 'queued' AND o.expires_at <= ?)`, now, graceCutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', failure_stage = 'dispatch',
			failure_code = 'expired', failed_at = ?, updated_at = ?
			WHERE status = 'queued'
			  AND otp_request_id IN (SELECT id FROM otp_requests WHERE expires_at <= ?)`, now, now, graceCutoff); err != nil {
			return err
		}
		return nil
	})
}

// RecoverOrphanedQueuedJobs runs once at server startup. Any queued job whose
// dispatch goroutine died with the previous process cannot make progress:
//   - verified OTPs are reconciled from their winning attempt;
//   - pre-commit attempts (offered/accepted) are closed as server_restart;
//   - queued jobs without a committed/started attempt fail safely in dispatch;
//   - committed/started jobs stay ambiguous for late reconciliation/expiry.
func (s *Store) RecoverOrphanedQueuedJobs(ctx context.Context, now int64) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.reconcileVerifiedQueuedTx(ctx, tx, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sms_attempts SET status = 'failed', error_code = 'server_restart', finished_at = ?
			WHERE status IN ('offered','accepted')
			  AND job_id IN (SELECT id FROM sms_jobs WHERE status = 'queued')`, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', failure_stage = 'dispatch',
			failure_code = 'server_restart', failed_at = ?, updated_at = ?
			WHERE status = 'queued'
			  AND NOT EXISTS (SELECT 1 FROM sms_attempts a WHERE a.job_id = sms_jobs.id AND a.status IN ('committed','started'))`,
			now, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE otp_requests SET status = 'failed', code_ciphertext = NULL, code_hash = '', updated_at = ?
			WHERE status = 'pending'
			  AND id IN (SELECT otp_request_id FROM sms_jobs WHERE status = 'failed' AND failure_stage = 'dispatch' AND failure_code = 'server_restart')`, now)
		return err
	})
}

// DeleteOTPRequest removes a terminal OTP request with its job/attempts
// (FK cascade). Pending requests or jobs still queued are rejected with
// ErrConflict so in-flight reservations and worker handshakes stay coherent.
func (s *Store) DeleteOTPRequest(ctx context.Context, id string) error {
	var reqStatus, jobStatus string
	err := s.db.QueryRowContext(ctx, `SELECT o.status, j.status FROM otp_requests o
		JOIN sms_jobs j ON j.otp_request_id = o.id WHERE o.id = ?`, id).Scan(&reqStatus, &jobStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if reqStatus == "pending" || jobStatus == "queued" {
		return fmt.Errorf("%w: la solicitud aún está en curso", ErrConflict)
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM otp_requests WHERE id = ?`, id)
	if err != nil {
		return err
	}
	s.CheckpointTruncate(ctx)
	return nil
}

// PurgeOldOTPRequests deletes terminal OTP requests older than cutoffMs along
// with their jobs/attempts (FK cascade). Pending requests and requests with a
// still-queued job are never purged.
func (s *Store) PurgeOldOTPRequests(ctx context.Context, cutoffMs int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM otp_requests
		WHERE created_at < ? AND status != 'pending'
		  AND NOT EXISTS (SELECT 1 FROM sms_jobs j WHERE j.otp_request_id = otp_requests.id AND j.status = 'queued')`, cutoffMs)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.CheckpointTruncate(ctx)
	}
	return n, nil
}

// --- Limit queries ----------------------------------------------------------

// LastOTPRequestTime returns the newest OTP request timestamp for a phone that
// actually reached dispatch (0 if none). Requests whose job failed before any
// SMS was sent (no_device, sending_disabled, server_restart, expired in
// dispatch) do not consume the resend cooldown.
func (s *Store) LastOTPRequestTime(ctx context.Context, phone string) (int64, error) {
	var ts sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(o.created_at)
		FROM otp_requests o JOIN sms_jobs j ON j.otp_request_id = o.id
		WHERE o.phone = ? AND NOT (j.status = 'failed' AND j.failure_stage = 'dispatch')`, phone).Scan(&ts); err != nil {
		return 0, err
	}
	return ts.Int64, nil
}

// CountOTPRequestsByPhoneInRange counts OTP requests for a phone in [start,
// end) that reached dispatch (failed dispatch jobs are excluded from the
// recipient daily quota).
func (s *Store) CountOTPRequestsByPhoneInRange(ctx context.Context, phone string, start, end int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)
		FROM otp_requests o JOIN sms_jobs j ON j.otp_request_id = o.id
		WHERE o.phone = ? AND o.created_at >= ? AND o.created_at < ?
		  AND NOT (j.status = 'failed' AND j.failure_stage = 'dispatch')`, phone, start, end).Scan(&n)
	return n, err
}

// AttemptReservations is the DB-backed view of open attempts. Queued jobs
// with an offered/accepted/committed/started attempt reserve their SIM and
// device slot until the attempt is closed or the job resolved, so an ambiguous
// job cannot be bypassed by a server restart or another dispatch goroutine.
type AttemptReservations struct {
	OpenBySim    map[int64]int
	OpenByDevice map[int64]int
	LastAttempt  map[int64]int64
}

// AttemptReservations loads active reservations and the newest attempt time
// per SIM.
func (s *Store) AttemptReservations(ctx context.Context) (AttemptReservations, error) {
	r := AttemptReservations{
		OpenBySim:    map[int64]int{},
		OpenByDevice: map[int64]int{},
		LastAttempt:  map[int64]int64{},
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.sim_id, COUNT(*)
		FROM sms_attempts a JOIN sms_jobs j ON j.id = a.job_id
		WHERE j.status = 'queued' AND a.status IN ('offered','accepted','committed','started')
		GROUP BY a.sim_id`)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return r, err
		}
		r.OpenBySim[id] = n
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return r, err
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT a.device_id, COUNT(*)
		FROM sms_attempts a JOIN sms_jobs j ON j.id = a.job_id
		WHERE j.status = 'queued' AND a.status IN ('offered','accepted','committed','started')
		GROUP BY a.device_id`)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return r, err
		}
		r.OpenByDevice[id] = n
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return r, err
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT sim_id, MAX(created_at) FROM sms_attempts GROUP BY sim_id`)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, ts int64
		if err := rows.Scan(&id, &ts); err != nil {
			return r, err
		}
		r.LastAttempt[id] = ts
	}
	return r, rows.Err()
}

// CountSentJobsInRange counts sent SMS jobs in [start, end), optionally scoped
// to an app (appID 0 = all apps).
func (s *Store) CountSentJobsInRange(ctx context.Context, appID int64, start, end int64) (int, error) {
	var n int
	var err error
	if appID > 0 {
		err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sms_jobs WHERE app_id = ? AND sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ?`, appID, start, end).Scan(&n)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sms_jobs WHERE sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ?`, start, end).Scan(&n)
	}
	return n, err
}

// SumSentCostInRange sums cost_cup of sent jobs in [start, end), optionally
// scoped to an app (appID 0 = all apps).
func (s *Store) SumSentCostInRange(ctx context.Context, appID int64, start, end int64) (float64, error) {
	var sum sql.NullFloat64
	var err error
	if appID > 0 {
		err = s.db.QueryRowContext(ctx, `SELECT SUM(cost_cup) FROM sms_jobs WHERE app_id = ? AND sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ?`, appID, start, end).Scan(&sum)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT SUM(cost_cup) FROM sms_jobs WHERE sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ?`, start, end).Scan(&sum)
	}
	return sum.Float64, err
}

func nullableString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func newAttemptID() string {
	// reuse otp.NewID without importing otp in this file's callers; kept local to avoid cycle noise
	return randomID("att")
}
