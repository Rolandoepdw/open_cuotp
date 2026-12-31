package store

import (
	"context"
	"database/sql"
	"strings"
)

// Metrics is the funnel and spend summary for a time range (optionally one app).
type Metrics struct {
	Requests       int     `json:"requests"`
	Verified       int     `json:"verified"`
	Sent           int     `json:"sent"`
	Delivered      int     `json:"delivered"`
	DeliveryFailed int     `json:"delivery_failed"`
	DispatchFailed int     `json:"dispatch_failed"`
	Unconfirmed    int     `json:"unconfirmed"`
	CostSaldo      float64 `json:"cost_saldo"`
	CostCUP        float64 `json:"cost_cup"`
}

// DeliveryRate returns delivered/sent (0 when no sends).
func (m Metrics) DeliveryRate() float64 {
	if m.Sent == 0 {
		return 0
	}
	return float64(m.Delivered) / float64(m.Sent)
}

// VerifyRate returns verified OTPs / SMS sent (0 when nothing was sent).
// Requests whose job failed in dispatch never reached the recipient and are
// excluded from the denominator, so a 503 does not look like a user failure.
func (m Metrics) VerifyRate() float64 {
	if m.Sent == 0 {
		return 0
	}
	return float64(m.Verified) / float64(m.Sent)
}

func appClause(col string, appID int64, args []any) (string, []any) {
	if appID > 0 {
		return " AND " + col + " = ?", append(args, appID)
	}
	return "", args
}

// Metrics aggregates requests created in [fromMs, toMs) and sent jobs in the
// same range, optionally scoped to an app (appID 0 = all).
func (s *Store) Metrics(ctx context.Context, fromMs, toMs int64, appID int64) (Metrics, error) {
	var m Metrics
	// OTP cohort: requests created in range and how many are verified.
	q := `SELECT COUNT(*), COALESCE(SUM(CASE WHEN status = 'verified' THEN 1 ELSE 0 END), 0)
		FROM otp_requests WHERE created_at >= ? AND created_at < ?`
	args := []any{fromMs, toMs}
	c, args2 := appClause("app_id", appID, args)
	if err := s.db.QueryRowContext(ctx, q+c, args2...).Scan(&m.Requests, &m.Verified); err != nil {
		return m, err
	}
	// Jobs sent in range.
	q = `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN status = 'delivered' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'failed' AND failure_stage = 'delivery' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(cost_cup), 0), COALESCE(SUM(cost_saldo), 0)
		FROM sms_jobs WHERE sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ?`
	args = []any{fromMs, toMs}
	c, args2 = appClause("app_id", appID, args)
	if err := s.db.QueryRowContext(ctx, q+c, args2...).Scan(&m.Sent, &m.Delivered, &m.DeliveryFailed, &m.CostCUP, &m.CostSaldo); err != nil {
		return m, err
	}
	m.CostCUP = RoundMoney(m.CostCUP)
	m.CostSaldo = RoundMoney(m.CostSaldo)
	if m.Unconfirmed = m.Sent - m.Delivered - m.DeliveryFailed; m.Unconfirmed < 0 {
		m.Unconfirmed = 0
	}
	// Jobs that failed before being sent.
	q = `SELECT COUNT(*) FROM sms_jobs WHERE status = 'failed' AND failure_stage = 'dispatch'
		AND created_at >= ? AND created_at < ?`
	args = []any{fromMs, toMs}
	c, args2 = appClause("app_id", appID, args)
	if err := s.db.QueryRowContext(ctx, q+c, args2...).Scan(&m.DispatchFailed); err != nil {
		return m, err
	}
	return m, nil
}

// SimMetrics is per-SIM performance and spend for a range.
type SimMetrics struct {
	SimID          int64   `json:"sim_id"`
	PhoneNumber    string  `json:"phone_number"`
	DeviceName     string  `json:"device_name"`
	Sent           int     `json:"sent"`
	Delivered      int     `json:"delivered"`
	DeliveryFailed int     `json:"delivery_failed"`
	CostSaldo      float64 `json:"cost_saldo"`
	CostCUP        float64 `json:"cost_cup"`
}

// MetricsBySIM aggregates sent jobs in [fromMs, toMs) grouped by SIM.
func (s *Store) MetricsBySIM(ctx context.Context, fromMs, toMs int64, appID int64) ([]SimMetrics, error) {
	q := `SELECT s.id, COALESCE(s.phone_number, ''), COALESCE(d.name, ''),
		COUNT(*),
		COALESCE(SUM(CASE WHEN j.status = 'delivered' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN j.status = 'failed' AND j.failure_stage = 'delivery' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(j.cost_saldo), 0), COALESCE(SUM(j.cost_cup), 0)
		FROM sms_jobs j
		JOIN sims s ON s.id = j.sim_id
		LEFT JOIN devices d ON d.id = s.device_id
		WHERE j.sent_at IS NOT NULL AND j.sent_at >= ? AND j.sent_at < ?`
	args := []any{fromMs, toMs}
	if appID > 0 {
		q += ` AND j.app_id = ?`
		args = append(args, appID)
	}
	q += ` GROUP BY s.id ORDER BY COUNT(*) DESC, s.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SimMetrics
	for rows.Next() {
		var m SimMetrics
		if err := rows.Scan(&m.SimID, &m.PhoneNumber, &m.DeviceName, &m.Sent, &m.Delivered, &m.DeliveryFailed, &m.CostSaldo, &m.CostCUP); err != nil {
			return nil, err
		}
		m.CostCUP = RoundMoney(m.CostCUP)
		m.CostSaldo = RoundMoney(m.CostSaldo)
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeviceMetrics is per-device performance and spend for a range (the device
// total across all its SIMs).
type DeviceMetrics struct {
	DeviceID       int64   `json:"device_id"`
	DeviceName     string  `json:"device_name"`
	Sent           int     `json:"sent"`
	Delivered      int     `json:"delivered"`
	DeliveryFailed int     `json:"delivery_failed"`
	CostSaldo      float64 `json:"cost_saldo"`
	CostCUP        float64 `json:"cost_cup"`
}

// MetricsByDevice aggregates sent jobs in [fromMs, toMs) grouped by device.
func (s *Store) MetricsByDevice(ctx context.Context, fromMs, toMs int64, appID int64) ([]DeviceMetrics, error) {
	q := `SELECT d.id, COALESCE(d.name, ''),
		COUNT(*),
		COALESCE(SUM(CASE WHEN j.status = 'delivered' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN j.status = 'failed' AND j.failure_stage = 'delivery' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(j.cost_saldo), 0), COALESCE(SUM(j.cost_cup), 0)
		FROM sms_jobs j
		JOIN devices d ON d.id = j.device_id
		WHERE j.sent_at IS NOT NULL AND j.sent_at >= ? AND j.sent_at < ?`
	args := []any{fromMs, toMs}
	if appID > 0 {
		q += ` AND j.app_id = ?`
		args = append(args, appID)
	}
	q += ` GROUP BY d.id ORDER BY COUNT(*) DESC, d.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceMetrics
	for rows.Next() {
		var m DeviceMetrics
		if err := rows.Scan(&m.DeviceID, &m.DeviceName, &m.Sent, &m.Delivered, &m.DeliveryFailed, &m.CostSaldo, &m.CostCUP); err != nil {
			return nil, err
		}
		m.CostCUP = RoundMoney(m.CostCUP)
		m.CostSaldo = RoundMoney(m.CostSaldo)
		out = append(out, m)
	}
	return out, rows.Err()
}

// LogFilter narrows the OTP/job log listing.
type LogFilter struct {
	AppID    int64
	Status   string
	FromMs   int64
	ToMs     int64
	Query    string
	Page     int
	PageSize int
}

// LogRow is one joined OTP request + SMS job row.
type LogRow struct {
	RequestID    string
	AppID        int64
	AppName      string
	Phone        string
	Purpose      string
	Reference    string
	OTPStatus    string
	Attempts     int
	MaxAttempts  int
	CreatedAt    int64
	ExpiresAt    int64
	VerifiedAt   *int64
	JobID        string
	JobStatus    string
	SimPhone     string
	DeviceName   string
	IsFallback   bool
	CostSaldo    *float64
	CostCUP      *float64
	FailureStage *string
	FailureCode  *string
	SentAt       *int64
	DeliveredAt  *int64
}

func logWhere(f LogFilter) (string, []any) {
	var conds []string
	var args []any
	if f.AppID > 0 {
		conds = append(conds, "o.app_id = ?")
		args = append(args, f.AppID)
	}
	if f.FromMs > 0 {
		conds = append(conds, "o.created_at >= ?")
		args = append(args, f.FromMs)
	}
	if f.ToMs > 0 {
		conds = append(conds, "o.created_at < ?")
		args = append(args, f.ToMs)
	}
	switch f.Status {
	case "verified", "pending", "expired", "locked", "failed_otp":
		st := f.Status
		if st == "failed_otp" {
			st = "failed"
		}
		conds = append(conds, "o.status = ?")
		args = append(args, st)
	case "queued", "sent", "delivered", "failed_job":
		st := f.Status
		if st == "failed_job" {
			st = "failed"
		}
		conds = append(conds, "j.status = ?")
		args = append(args, st)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		phoneDigits := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(q)
		conds = append(conds, "(o.phone LIKE ? OR o.reference LIKE ? OR o.purpose LIKE ? OR o.id = ? OR j.id = ?)")
		args = append(args, "%"+phoneDigits+"%", "%"+q+"%", "%"+q+"%", q, q)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListLogs returns paginated log rows newest first plus the filtered total.
func (s *Store) ListLogs(ctx context.Context, f LogFilter) ([]LogRow, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize <= 0 || f.PageSize > 200 {
		f.PageSize = 25
	}
	where, args := logWhere(f)
	var total int
	countQ := `SELECT COUNT(*) FROM otp_requests o JOIN apps a ON a.id = o.app_id
		JOIN sms_jobs j ON j.otp_request_id = o.id` + where
	if err := s.db.QueryRowContext(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT o.id, o.app_id, a.name, o.phone, o.purpose, o.reference, o.status, o.attempts, o.max_attempts,
		o.created_at, o.expires_at, o.verified_at,
		j.id, j.status, COALESCE(s.phone_number, ''), COALESCE(d.name, ''), j.is_fallback, j.cost_saldo, j.cost_cup,
		j.failure_stage, j.failure_code, j.sent_at, j.delivered_at
		FROM otp_requests o
		JOIN apps a ON a.id = o.app_id
		JOIN sms_jobs j ON j.otp_request_id = o.id
		LEFT JOIN sims s ON s.id = j.sim_id
		LEFT JOIN devices d ON d.id = j.device_id` + where + ` ORDER BY o.created_at DESC, o.id DESC LIMIT ? OFFSET ?`
	args = append(args, f.PageSize, (f.Page-1)*f.PageSize)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []LogRow
	for rows.Next() {
		var r LogRow
		var fb int
		var verified, sentAt, deliveredAt sql.NullInt64
		var costSaldoF, costCUPF sql.NullFloat64
		var failStage, failCode sql.NullString
		if err := rows.Scan(&r.RequestID, &r.AppID, &r.AppName, &r.Phone, &r.Purpose, &r.Reference, &r.OTPStatus,
			&r.Attempts, &r.MaxAttempts, &r.CreatedAt, &r.ExpiresAt, &verified,
			&r.JobID, &r.JobStatus, &r.SimPhone, &r.DeviceName, &fb, &costSaldoF, &costCUPF,
			&failStage, &failCode, &sentAt, &deliveredAt); err != nil {
			return nil, 0, err
		}
		r.IsFallback = fb != 0
		if verified.Valid {
			v := verified.Int64
			r.VerifiedAt = &v
		}
		if costSaldoF.Valid {
			v := costSaldoF.Float64
			r.CostSaldo = &v
		}
		if costCUPF.Valid {
			v := costCUPF.Float64
			r.CostCUP = &v
		}
		if failStage.Valid {
			v := failStage.String
			r.FailureStage = &v
		}
		if failCode.Valid {
			v := failCode.String
			r.FailureCode = &v
		}
		if sentAt.Valid {
			v := sentAt.Int64
			r.SentAt = &v
		}
		if deliveredAt.Valid {
			v := deliveredAt.Int64
			r.DeliveredAt = &v
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// CountDevices returns total and active device counts plus configured SIMs.
type DeviceCounts struct {
	Devices int
	Active  int
	Sims    int
}

// UsageSummary is the quota/budget consumption of an app or of the whole
// service: SMS sent in the day plus jobs currently queued (reserved slots).
type UsageSummary struct {
	Sent    int
	CostCUP float64
	Queued  int
}

// UsageInRange counts sent jobs in [startMs, endMs) and all jobs still queued
// (in flight) regardless of creation time. Used under the service send lock to
// reserve quota and budget before dispatch.
func (s *Store) UsageInRange(ctx context.Context, appID int64, startMs, endMs int64) (UsageSummary, error) {
	q := `SELECT
		COALESCE(SUM(CASE WHEN sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ? THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ? THEN cost_cup ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'queued' THEN 1 ELSE 0 END), 0)
		FROM sms_jobs WHERE 1 = 1`
	args := []any{startMs, endMs, startMs, endMs}
	if appID > 0 {
		q += ` AND app_id = ?`
		args = append(args, appID)
	}
	var u UsageSummary
	if err := s.db.QueryRowContext(ctx, q, args...).Scan(&u.Sent, &u.CostCUP, &u.Queued); err != nil {
		return u, err
	}
	u.CostCUP = RoundMoney(u.CostCUP)
	return u, nil
}

// DeviceCounts returns basic counts for overview/empty states.
func (s *Store) DeviceCounts(ctx context.Context) (DeviceCounts, error) {
	var c DeviceCounts
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN status = 'active' THEN 1 ELSE 0 END), 0) FROM devices`).Scan(&c.Devices, &c.Active); err != nil {
		return c, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sims WHERE is_active = 1 AND phone_number IS NOT NULL`).Scan(&c.Sims); err != nil {
		return c, err
	}
	return c, nil
}
