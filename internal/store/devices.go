package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

// Device is a physical Android phone.
type Device struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Status           string `json:"status"`
	PairingExpiresAt *int64 `json:"pairing_expires_at,omitempty"`
	PairedAt         *int64 `json:"paired_at"`
	LastSeenAt       *int64 `json:"last_seen_at"`
	BatteryLevel     *int   `json:"battery_level"`
	IsCharging       *bool  `json:"is_charging"`
	Model            string `json:"model"`
	AndroidVersion   string `json:"android_version"`
	AppVersion       string `json:"app_version"`
	MaxInflight      int    `json:"max_inflight"`
	HasToken         bool   `json:"has_token"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// Sim is a phone line inside a device (slot 0 or 1).
type Sim struct {
	ID                    int64    `json:"id"`
	DeviceID              int64    `json:"device_id"`
	Slot                  int      `json:"slot"`
	PhoneNumber           *string  `json:"phone_number"`
	Carrier               string   `json:"carrier"`
	IsPresent             bool     `json:"is_present"`
	SignalLevel           int      `json:"signal_level"`
	IsActive              bool     `json:"is_active"`
	DailyLimit            int      `json:"daily_limit"`
	MinIntervalSeconds    int      `json:"min_interval_seconds"`
	SMSCostSaldoOverride  *float64 `json:"sms_cost_saldo_override"`
	SaldoPriceCUPOverride *float64 `json:"saldo_price_cup_override"`
	TitularAppID          *int64   `json:"titular_app_id"`
	CreatedAt             int64    `json:"created_at"`
	UpdatedAt             int64    `json:"updated_at"`
}

// SimReport is one slot reported by the worker.
type SimReport struct {
	Slot        int    `json:"slot"`
	Present     bool   `json:"present"`
	Carrier     string `json:"carrier"`
	SignalLevel int    `json:"signal_level"`
}

// Telemetry is device + SIM state reported over the worker socket.
type Telemetry struct {
	BatteryLevel   *int        `json:"battery_level,omitempty"`
	IsCharging     *bool       `json:"is_charging,omitempty"`
	Model          string      `json:"model,omitempty"`
	AndroidVersion string      `json:"android_version,omitempty"`
	AppVersion     string      `json:"app_version,omitempty"`
	Sims           []SimReport `json:"sims"`
}

// SimUsage is today's sent aggregate for one SIM.
type SimUsage struct {
	Sent       int
	CostCUP    float64
	LastSentAt int64
}

func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var pairingExp, pairedAt, lastSeen sql.NullInt64
	var battery sql.NullInt64
	var charging sql.NullInt64
	var tokenHash sql.NullString
	err := row.Scan(&d.ID, &d.Name, &d.Status, &tokenHash, &pairingExp, &pairedAt, &lastSeen,
		&battery, &charging, &d.Model, &d.AndroidVersion, &d.AppVersion, &d.MaxInflight, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return d, err
	}
	d.HasToken = tokenHash.Valid && tokenHash.String != ""
	if pairingExp.Valid {
		v := pairingExp.Int64
		d.PairingExpiresAt = &v
	}
	if pairedAt.Valid {
		v := pairedAt.Int64
		d.PairedAt = &v
	}
	if lastSeen.Valid {
		v := lastSeen.Int64
		d.LastSeenAt = &v
	}
	if battery.Valid {
		v := int(battery.Int64)
		d.BatteryLevel = &v
	}
	if charging.Valid {
		v := charging.Int64 != 0
		d.IsCharging = &v
	}
	return d, nil
}

const deviceColumns = `id, name, status, token_hash, pairing_expires_at, paired_at, last_seen_at,
	battery_level, is_charging, model, android_version, app_version, max_inflight, created_at, updated_at`

// CreateDevice registers a phone pending pairing.
func (s *Store) CreateDevice(ctx context.Context, name string) (Device, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return Device{}, errors.New("el nombre del teléfono es obligatorio (máx. 80 caracteres)")
	}
	now := s.nowMs()
	res, err := s.db.ExecContext(ctx, `INSERT INTO devices (name, status, created_at, updated_at) VALUES (?, 'pending', ?, ?)`, name, now, now)
	if err != nil {
		return Device{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetDevice(ctx, id)
}

// GetDevice loads a device.
func (s *Store) GetDevice(ctx context.Context, id int64) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	return d, err
}

// ListDevices returns all devices ordered by id.
func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceColumns+` FROM devices ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpdateDevice edits the admin name and inflight limit.
func (s *Store) UpdateDevice(ctx context.Context, id int64, name string, maxInflight int) (Device, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return Device{}, errors.New("el nombre del teléfono es obligatorio (máx. 80 caracteres)")
	}
	if maxInflight < 1 || maxInflight > 10 {
		return Device{}, errors.New("el máximo de envíos concurrentes debe estar entre 1 y 10")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET name = ?, max_inflight = ?, updated_at = ? WHERE id = ?`,
		name, maxInflight, s.nowMs(), id)
	if err != nil {
		return Device{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Device{}, ErrNotFound
	}
	return s.GetDevice(ctx, id)
}

// SetDeviceStatus switches between pending/active/paused.
func (s *Store) SetDeviceStatus(ctx context.Context, id int64, status string) (Device, error) {
	switch status {
	case "pending", "active", "paused":
	default:
		return Device{}, errors.New("estado de teléfono inválido")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET status = ?, updated_at = ? WHERE id = ? AND status != 'revoked'`,
		status, s.nowMs(), id)
	if err != nil {
		return Device{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Device{}, ErrNotFound
	}
	return s.GetDevice(ctx, id)
}

// RevokeDevice invalidates the token, pairing code and marks it revoked.
func (s *Store) RevokeDevice(ctx context.Context, id int64) (Device, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET status = 'revoked', token_hash = NULL, pairing_code_hash = NULL,
		pairing_expires_at = NULL, updated_at = ? WHERE id = ?`, s.nowMs(), id)
	if err != nil {
		return Device{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Device{}, ErrNotFound
	}
	return s.GetDevice(ctx, id)
}

// SetPairingCode stores a hashed pairing code with expiry.
func (s *Store) SetPairingCode(ctx context.Context, deviceID int64, codeHash string, expiresAt int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET pairing_code_hash = ?, pairing_expires_at = ?, updated_at = ? WHERE id = ?`,
		codeHash, expiresAt, s.nowMs(), deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FindDeviceByPairingCodeHash returns the device owning a valid, unexpired
// keyed pairing-code hash (SEC-11: callers compute otp.HashPairingCodeWithSecret).
func (s *Store) FindDeviceByPairingCodeHash(ctx context.Context, codeHash string) (Device, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices
		WHERE pairing_code_hash = ? AND pairing_expires_at > ?`, codeHash, s.nowMs())
	d, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	return d, err
}

// ClearExpiredPairingCodes removes pairing hashes whose TTL elapsed so stale
// verifiers are not kept at rest.
func (s *Store) ClearExpiredPairingCodes(ctx context.Context, nowMs int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET pairing_code_hash = NULL, pairing_expires_at = NULL, updated_at = ?
		WHERE pairing_code_hash IS NOT NULL AND pairing_expires_at IS NOT NULL AND pairing_expires_at <= ?`, nowMs, nowMs)
	return err
}

// CompletePairing atomically consumes a valid unexpired pairing-code hash,
// rotates the device token (hash), activates the device and records worker
// metadata. A read-only pre-check avoids a SQLite write lock for wrong codes.
// Concurrent or repeated uses of the same code fail with ErrNotFound because
// the code hash is still part of the conditional UPDATE predicate.
func (s *Store) CompletePairing(ctx context.Context, codeHash, tokenHash, model, androidVersion, appVersion string) (Device, error) {
	now := s.nowMs()
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM devices WHERE pairing_code_hash = ? AND pairing_expires_at > ?`, codeHash, now).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET
		token_hash = ?, status = 'active', pairing_code_hash = NULL, pairing_expires_at = NULL,
		paired_at = ?, model = ?, android_version = ?, app_version = ?, updated_at = ?
		WHERE pairing_code_hash = ? AND pairing_expires_at > ?`,
		tokenHash, now, truncate(model, 80), truncate(androidVersion, 40), truncate(appVersion, 40), now, codeHash, now)
	if err != nil {
		return Device{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Device{}, ErrNotFound
	}
	return s.DeviceByTokenHash(ctx, tokenHash)
}

// DeviceByTokenHash resolves a bearer token hash for WebSocket auth.
func (s *Store) DeviceByTokenHash(ctx context.Context, tokenHash string) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE token_hash = ?`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	return d, err
}

// ApplyTelemetry updates device telemetry and reconciles the two SIM slots.
// Slots always exist after the first report (even if absent) so the admin can
// configure them ahead of inserting a SIM.
func (s *Store) ApplyTelemetry(ctx context.Context, deviceID int64, t Telemetry) error {
	now := s.nowMs()
	bySlot := map[int]SimReport{}
	for _, r := range t.Sims {
		if r.Slot != 0 && r.Slot != 1 {
			continue
		}
		if r.SignalLevel < 0 {
			r.SignalLevel = 0
		}
		if r.SignalLevel > 4 {
			r.SignalLevel = 4
		}
		r.Carrier = truncate(strings.TrimSpace(r.Carrier), 60)
		bySlot[r.Slot] = r
	}
	var battery any
	if t.BatteryLevel != nil {
		v := *t.BatteryLevel
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		battery = v
	}
	var charging any
	if t.IsCharging != nil {
		charging = boolInt(*t.IsCharging)
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE devices SET
			last_seen_at = ?,
			battery_level = COALESCE(?, battery_level),
			is_charging = COALESCE(?, is_charging),
			model = CASE WHEN ? <> '' THEN ? ELSE model END,
			android_version = CASE WHEN ? <> '' THEN ? ELSE android_version END,
			app_version = CASE WHEN ? <> '' THEN ? ELSE app_version END,
			updated_at = ?
			WHERE id = ?`,
			now, battery, charging,
			truncate(t.Model, 80), truncate(t.Model, 80),
			truncate(t.AndroidVersion, 40), truncate(t.AndroidVersion, 40),
			truncate(t.AppVersion, 40), truncate(t.AppVersion, 40),
			now, deviceID)
		if err != nil {
			return err
		}
		// Only reconcile SIM slots when the worker sent a SIM report. A
		// heartbeat without sims must not mark existing SIMs absent.
		if t.Sims == nil {
			return nil
		}
		for slot := 0; slot <= 1; slot++ {
			r, ok := bySlot[slot]
			present := 0
			if ok && r.Present {
				present = 1
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO sims (device_id, slot, carrier, is_present, signal_level, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(device_id, slot) DO UPDATE SET
				  carrier = excluded.carrier,
				  is_present = excluded.is_present,
				  signal_level = excluded.signal_level,
				  updated_at = excluded.updated_at`,
				deviceID, slot, r.Carrier, present, r.SignalLevel, now, now)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

const simColumns = `id, device_id, slot, phone_number, carrier, is_present, signal_level, is_active,
	daily_limit, min_interval_seconds, sms_cost_saldo_override, saldo_price_cup_override, titular_app_id,
	created_at, updated_at`

func scanSimFull(row interface{ Scan(...any) error }) (Sim, error) {
	var sim Sim
	var phone sql.NullString
	var present, active int
	var costSaldo, saldoCUP sql.NullFloat64
	var titular sql.NullInt64
	err := row.Scan(&sim.ID, &sim.DeviceID, &sim.Slot, &phone, &sim.Carrier, &present, &sim.SignalLevel,
		&active, &sim.DailyLimit, &sim.MinIntervalSeconds, &costSaldo, &saldoCUP, &titular, &sim.CreatedAt, &sim.UpdatedAt)
	if err != nil {
		return sim, err
	}
	if phone.Valid {
		v := phone.String
		sim.PhoneNumber = &v
	}
	sim.IsPresent = present != 0
	sim.IsActive = active != 0
	if costSaldo.Valid {
		v := costSaldo.Float64
		sim.SMSCostSaldoOverride = &v
	}
	if saldoCUP.Valid {
		v := saldoCUP.Float64
		sim.SaldoPriceCUPOverride = &v
	}
	if titular.Valid {
		v := titular.Int64
		sim.TitularAppID = &v
	}
	return sim, nil
}

// GetSim loads one SIM.
func (s *Store) GetSim(ctx context.Context, id int64) (Sim, error) {
	sim, err := scanSimFull(s.db.QueryRowContext(ctx, `SELECT `+simColumns+` FROM sims WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Sim{}, ErrNotFound
	}
	return sim, err
}

// ListSimsByDevice returns slots 0/1 for a device.
func (s *Store) ListSimsByDevice(ctx context.Context, deviceID int64) ([]Sim, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+simColumns+` FROM sims WHERE device_id = ? ORDER BY slot`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sim
	for rows.Next() {
		sim, err := scanSimFull(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sim)
	}
	return out, rows.Err()
}

// ListAllSims returns every SIM ordered by device then slot.
func (s *Store) ListAllSims(ctx context.Context) ([]Sim, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+simColumns+` FROM sims ORDER BY device_id, slot`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sim
	for rows.Next() {
		sim, err := scanSimFull(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sim)
	}
	return out, rows.Err()
}

// SimUpdate is the admin-editable view of a SIM.
type SimUpdate struct {
	PhoneNumber           string
	IsActive              bool
	DailyLimit            int
	MinIntervalSeconds    int
	SMSCostSaldoOverride  *float64
	SaldoPriceCUPOverride *float64
	TitularAppID          *int64
}

// UpdateSim validates and saves admin SIM configuration. Assigning an app as
// titular clears any previous titular SIM of that app (transfer semantics).
func (s *Store) UpdateSim(ctx context.Context, id int64, in SimUpdate) (Sim, error) {
	phone := strings.TrimSpace(in.PhoneNumber)
	var phoneVal any
	if phone != "" {
		norm, err := otp.NormalizePhone(phone)
		if err != nil {
			return Sim{}, fmt.Errorf("número de la SIM inválido: %w", err)
		}
		phoneVal = norm
	}
	if in.IsActive && phone == "" {
		return Sim{}, errors.New("para activar la SIM debes indicar su número")
	}
	if in.DailyLimit < 1 || in.DailyLimit > 100000 {
		return Sim{}, errors.New("el límite diario de la SIM debe estar entre 1 y 100000")
	}
	if in.MinIntervalSeconds < 0 || in.MinIntervalSeconds > 3600 {
		return Sim{}, errors.New("el intervalo mínimo debe estar entre 0 y 3600 segundos")
	}
	if in.SMSCostSaldoOverride != nil {
		v := RoundMoney(*in.SMSCostSaldoOverride)
		if !validMoney(v) || v > 1e6 {
			return Sim{}, errors.New("el precio del SMS en saldo es inválido")
		}
		in.SMSCostSaldoOverride = &v
	}
	if in.SaldoPriceCUPOverride != nil {
		v := RoundMoney(*in.SaldoPriceCUPOverride)
		if !validMoney(v) || v > 1e9 {
			return Sim{}, errors.New("el valor del saldo en CUP es inválido")
		}
		in.SaldoPriceCUPOverride = &v
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if in.TitularAppID != nil {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM apps WHERE id = ?`, *in.TitularAppID).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return errors.New("la app titular seleccionada no existe")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE sims SET titular_app_id = NULL, updated_at = ? WHERE titular_app_id = ? AND id != ?`,
				s.nowMs(), *in.TitularAppID, id); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE sims SET
			phone_number = ?, is_active = ?, daily_limit = ?, min_interval_seconds = ?,
			sms_cost_saldo_override = ?, saldo_price_cup_override = ?, titular_app_id = ?, updated_at = ?
			WHERE id = ?`,
			phoneVal, boolInt(in.IsActive), in.DailyLimit, in.MinIntervalSeconds,
			nullableReal(in.SMSCostSaldoOverride), nullableReal(in.SaldoPriceCUPOverride),
			nullableInt(in.TitularAppID), s.nowMs(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Sim{}, fmt.Errorf("%w: el número de SIM ya está registrado", ErrConflict)
		}
		return Sim{}, err
	}
	return s.GetSim(ctx, id)
}

func nullableReal(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullableInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// SimUsageForRange returns sent counts, cost and last sent timestamp per SIM.
func (s *Store) SimUsageForRange(ctx context.Context, startMs, endMs int64) (map[int64]SimUsage, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sim_id, COUNT(*), COALESCE(SUM(cost_cup), 0), COALESCE(MAX(sent_at), 0)
		FROM sms_jobs
		WHERE sent_at IS NOT NULL AND sent_at >= ? AND sent_at < ? AND sim_id IS NOT NULL
		GROUP BY sim_id`, startMs, endMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]SimUsage{}
	for rows.Next() {
		var simID int64
		var u SimUsage
		if err := rows.Scan(&simID, &u.Sent, &u.CostCUP, &u.LastSentAt); err != nil {
			return nil, err
		}
		out[simID] = u
	}
	return out, rows.Err()
}

// TitularSimIDForApp returns the SIM currently designated titular for the app,
// or 0 when none is assigned.
func (s *Store) TitularSimIDForApp(ctx context.Context, appID int64) (int64, error) {
	var id sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM sims WHERE titular_app_id = ?`, appID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id.Int64, err
}
