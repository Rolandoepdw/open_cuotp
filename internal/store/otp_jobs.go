package store

import (
	"context"
	"database/sql"
	"errors"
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
	res, err := s.db.ExecContext(ctx, `UPDATE otp_requests SET status = 'verified', verified_at = ?, code_ciphertext = NULL, updated_at = ?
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
		updated_at = ?
		WHERE id = ? AND status = 'pending'`, now, id)
	if err != nil {
		return OTPRequest{}, err
	}
	return s.GetOTPRequest(ctx, id)
}

// SetOTPStatusAndClear updates status for a request and clears ciphertext.
func (s *Store) SetOTPStatusAndClear(ctx context.Context, id, status string, now int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE otp_requests SET status = ?, code_ciphertext = NULL, updated_at = ?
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

// MarkAttemptSent records SENT OK with the raw result code. Idempotent.
func (s *Store) MarkAttemptSent(ctx context.Context, attemptID string, sentResultCode int, now int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET status = 'sent', sent_result_code = ?,
		started_at = COALESCE(started_at, ?), finished_at = ?
		WHERE id = ? AND status NOT IN ('sent', 'failed')`, sentResultCode, now, now, attemptID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetAttemptDeliveryResult stores the raw delivery receipt code.
func (s *Store) SetAttemptDeliveryResult(ctx context.Context, attemptID string, code int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sms_attempts SET delivery_result_code = ? WHERE id = ?`, code, attemptID)
	return err
}

// MarkJobSent records a successful SENT, snapshots cost and clears the OTP
// ciphertext. Returns false when the job was already sent/failed (idempotent).
func (s *Store) MarkJobSent(ctx context.Context, jobID string, simID, deviceID int64, isFallback bool,
	costSaldo, costCUP float64, now int64) (bool, error) {
	var changed bool
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'sent', sim_id = ?, device_id = ?,
			is_fallback = ?, cost_saldo = ?, cost_cup = ?, sent_at = ?, failure_stage = NULL, failure_code = NULL,
			updated_at = ?
			WHERE id = ? AND status = 'queued'`,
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
		_, err = tx.ExecContext(ctx, `UPDATE otp_requests SET status = 'failed', code_ciphertext = NULL, updated_at = ?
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

// ExpireStale expires pending OTPs past their deadline, fails queued jobs for
// them, and closes open attempts. Safe to run periodically.
func (s *Store) ExpireStale(ctx context.Context, now int64) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		// Open attempts of jobs whose OTP already expired become failed.
		if _, err := tx.ExecContext(ctx, `UPDATE sms_attempts SET status = 'failed', error_code = 'expired', finished_at = ?
			WHERE status IN ('offered','accepted','committed','started')
			  AND job_id IN (SELECT j.id FROM sms_jobs j JOIN otp_requests o ON o.id = j.otp_request_id
			                 WHERE j.status = 'queued' AND o.expires_at <= ?)`, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sms_jobs SET status = 'failed', failure_stage = 'dispatch',
			failure_code = 'expired', failed_at = ?, updated_at = ?
			WHERE status = 'queued'
			  AND otp_request_id IN (SELECT id FROM otp_requests WHERE expires_at <= ?)`, now, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE otp_requests SET status = 'failed', code_ciphertext = NULL, updated_at = ?
			WHERE status = 'pending' AND expires_at <= ?
			  AND id IN (SELECT otp_request_id FROM sms_jobs WHERE status = 'failed' AND failure_stage = 'dispatch')`, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE otp_requests SET status = 'expired', code_ciphertext = NULL, updated_at = ?
			WHERE status = 'pending' AND expires_at <= ?`, now, now); err != nil {
			return err
		}
		return nil
	})
}

// --- Limit queries ----------------------------------------------------------

// LastOTPRequestTime returns the newest OTP request timestamp for a phone (0 if none).
func (s *Store) LastOTPRequestTime(ctx context.Context, phone string) (int64, error) {
	var ts sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(created_at) FROM otp_requests WHERE phone = ?`, phone).Scan(&ts); err != nil {
		return 0, err
	}
	return ts.Int64, nil
}

// CountOTPRequestsByPhoneInRange counts accepted OTP requests for a phone in
// [start, end).
func (s *Store) CountOTPRequestsByPhoneInRange(ctx context.Context, phone string, start, end int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM otp_requests WHERE phone = ? AND created_at >= ? AND created_at < ?`, phone, start, end).Scan(&n)
	return n, err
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
