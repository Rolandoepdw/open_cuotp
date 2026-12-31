package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

// App is an API client (KHouse, etc.).
type App struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	APIKeyHash     string  `json:"-"`
	APIKeyHint     string  `json:"api_key_hint"`
	IsActive       bool    `json:"is_active"`
	OTPTTLSeconds  *int    `json:"otp_ttl_seconds"`
	OTPMaxAttempts *int    `json:"otp_max_attempts"`
	DailySMSLimit  int     `json:"daily_sms_limit"`
	DailyBudgetCUP float64 `json:"daily_budget_cup"`
	CreatedAt      int64   `json:"created_at"`
	UpdatedAt      int64   `json:"updated_at"`
}

// ValidateAppOverrides checks the optional per-app fields.
func ValidateAppOverrides(a App) error {
	if strings.TrimSpace(a.Name) == "" || len(a.Name) > 80 {
		return errors.New("el nombre de la app es obligatorio (máx. 80 caracteres)")
	}
	if a.OTPTTLSeconds != nil && !ValidTTLSeconds(*a.OTPTTLSeconds) {
		return errors.New("el TTL de la app debe estar entre 60 y 3600 segundos y ser múltiplo de 60")
	}
	if a.OTPMaxAttempts != nil && (*a.OTPMaxAttempts < 1 || *a.OTPMaxAttempts > 20) {
		return errors.New("los intentos de la app deben estar entre 1 y 20")
	}
	if a.DailySMSLimit < 0 || a.DailySMSLimit > 10_000_000 {
		return errors.New("la cuota diaria de SMS de la app es inválida")
	}
	if !validMoney(a.DailyBudgetCUP) || a.DailyBudgetCUP > 1e9 {
		return errors.New("el presupuesto diario de la app es inválido")
	}
	return nil
}

func scanApp(row interface{ Scan(...any) error }) (App, error) {
	var a App
	var active int
	var ttl, attempts sql.NullInt64
	err := row.Scan(&a.ID, &a.Name, &a.APIKeyHash, &a.APIKeyHint, &active, &ttl, &attempts,
		&a.DailySMSLimit, &a.DailyBudgetCUP, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return a, err
	}
	a.IsActive = active != 0
	if ttl.Valid {
		v := int(ttl.Int64)
		a.OTPTTLSeconds = &v
	}
	if attempts.Valid {
		v := int(attempts.Int64)
		a.OTPMaxAttempts = &v
	}
	return a, nil
}

const appColumns = `id, name, api_key_hash, api_key_hint, is_active, otp_ttl_seconds, otp_max_attempts,
	daily_sms_limit, daily_budget_cup, created_at, updated_at`

// CreateApp inserts an app and returns its one-time API key.
func (s *Store) CreateApp(ctx context.Context, name string) (App, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return App{}, "", errors.New("el nombre de la app es obligatorio (máx. 80 caracteres)")
	}
	plain, hint, hash := otp.GenerateAPIKey()
	now := s.nowMs()
	res, err := s.db.ExecContext(ctx, `INSERT INTO apps (name, api_key_hash, api_key_hint, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		name, hash, hint, now, now)
	if err != nil {
		return App{}, "", err
	}
	id, _ := res.LastInsertId()
	app, err := s.GetApp(ctx, id)
	return app, plain, err
}

// GetApp loads an app by id.
func (s *Store) GetApp(ctx context.Context, id int64) (App, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+appColumns+` FROM apps WHERE id = ?`, id)
	a, err := scanApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return App{}, ErrNotFound
	}
	return a, err
}

// GetAppByKeyHash resolves an API key hash to an active-capable app.
func (s *Store) GetAppByKeyHash(ctx context.Context, hash string) (App, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+appColumns+` FROM apps WHERE api_key_hash = ?`, hash)
	a, err := scanApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return App{}, ErrNotFound
	}
	return a, err
}

// ListApps returns all apps ordered by creation.
func (s *Store) ListApps(ctx context.Context) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appColumns+` FROM apps ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateApp saves editable app fields (not the API key).
func (s *Store) UpdateApp(ctx context.Context, a App) (App, error) {
	a.Name = strings.TrimSpace(a.Name)
	a.DailyBudgetCUP = RoundMoney(a.DailyBudgetCUP)
	if err := ValidateAppOverrides(a); err != nil {
		return App{}, err
	}
	var ttl, attempts any
	if a.OTPTTLSeconds != nil {
		ttl = *a.OTPTTLSeconds
	}
	if a.OTPMaxAttempts != nil {
		attempts = *a.OTPMaxAttempts
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE apps SET name = ?, is_active = ?, otp_ttl_seconds = ?, otp_max_attempts = ?,
			  daily_sms_limit = ?, daily_budget_cup = ?, updated_at = ?
			WHERE id = ?`,
			a.Name, boolInt(a.IsActive), ttl, attempts, a.DailySMSLimit, a.DailyBudgetCUP, s.nowMs(), a.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		var digits, globalTTL int
		if err := tx.QueryRowContext(ctx, `SELECT otp_code_digits, otp_ttl_seconds FROM settings WHERE id = 1`).Scan(&digits, &globalTTL); err != nil {
			return err
		}
		return validateAllTemplates(ctx, tx, digits, globalTTL, a.ID)
	})
	if err != nil {
		return App{}, err
	}
	return s.GetApp(ctx, a.ID)
}

// RotateAppKey replaces the API key and returns the new plaintext once.
func (s *Store) RotateAppKey(ctx context.Context, id int64) (App, string, error) {
	plain, hint, hash := otp.GenerateAPIKey()
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET api_key_hash = ?, api_key_hint = ?, updated_at = ? WHERE id = ?`,
		hash, hint, s.nowMs(), id)
	if err != nil {
		return App{}, "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return App{}, "", ErrNotFound
	}
	app, err := s.GetApp(ctx, id)
	return app, plain, err
}

// DeleteApp removes an app only when it has no OTP history.
func (s *Store) DeleteApp(ctx context.Context, id int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM otp_requests WHERE app_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: la app tiene historial de OTP y no se puede eliminar; desactívala", ErrConflict)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM apps WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return ErrNotFound
	}
	return nil
}
