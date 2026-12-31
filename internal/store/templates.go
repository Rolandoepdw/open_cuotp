package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

// Template is an SMS body for one (app, purpose) pair.
type Template struct {
	ID        int64  `json:"id"`
	AppID     int64  `json:"app_id"`
	Purpose   string `json:"purpose"`
	Name      string `json:"name"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func (s *Store) validateTemplate(ctx context.Context, appID int64, purpose, name, body string) (string, string, string, error) {
	purpose = strings.TrimSpace(purpose)
	name = strings.TrimSpace(name)
	body = strings.TrimSpace(body)
	if !otp.ValidPurpose(purpose) {
		return "", "", "", errors.New("el propósito debe ser un slug en minúsculas (a-z, 0-9, _ o -; máx. 32)")
	}
	if len(name) > 60 {
		return "", "", "", errors.New("el nombre de la plantilla es demasiado largo")
	}
	settings, err := s.GetSettings(ctx)
	if err != nil {
		return "", "", "", err
	}
	app, err := s.GetApp(ctx, appID)
	if err != nil {
		return "", "", "", err
	}
	if err := otp.ValidateTemplate(body, settings.OTPCodeDigits, settings.EffectiveTTL(&app)/60); err != nil {
		return "", "", "", err
	}
	return purpose, name, body, nil
}

// validateAllTemplates checks that every template still renders within one
// GSM-7 segment for its app's effective TTL/digits after a settings or app
// override change. Runs inside the same transaction as the change.
func validateAllTemplates(ctx context.Context, q querier, codeDigits, globalTTL int, appID int64) error {
	qry := `SELECT t.purpose, t.body, COALESCE(t.name, ''), a.name, COALESCE(a.otp_ttl_seconds, ?)
		FROM sms_templates t JOIN apps a ON a.id = t.app_id`
	args := []any{globalTTL}
	if appID > 0 {
		qry += ` WHERE t.app_id = ?`
		args = append(args, appID)
	}
	rows, err := q.QueryContext(ctx, qry, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var purpose, body, tplName, appName string
		var ttl int
		if err := rows.Scan(&purpose, &body, &tplName, &appName, &ttl); err != nil {
			return err
		}
		minutes := ttl / 60
		if minutes < 1 {
			minutes = 1
		}
		if err := otp.ValidateTemplate(body, codeDigits, minutes); err != nil {
			label := purpose
			if tplName != "" {
				label = tplName + " (" + purpose + ")"
			}
			return fmt.Errorf("la plantilla %q de %s quedaría inválida con %d dígitos y TTL %d s: %w", label, appName, codeDigits, ttl, err)
		}
	}
	return rows.Err()
}

// CreateTemplate validates and inserts a template for an app.
func (s *Store) CreateTemplate(ctx context.Context, appID int64, purpose, name, body string) (Template, error) {
	purpose, name, body, err := s.validateTemplate(ctx, appID, purpose, name, body)
	if err != nil {
		return Template{}, err
	}
	now := s.nowMs()
	res, err := s.db.ExecContext(ctx, `INSERT INTO sms_templates (app_id, purpose, name, body, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		appID, purpose, name, body, now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Template{}, ErrConflict
		}
		return Template{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetTemplate(ctx, id)
}

func scanTemplate(row interface{ Scan(...any) error }) (Template, error) {
	var t Template
	err := row.Scan(&t.ID, &t.AppID, &t.Purpose, &t.Name, &t.Body, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

const templateColumns = `id, app_id, purpose, name, body, created_at, updated_at`

// GetTemplate loads a template by id.
func (s *Store) GetTemplate(ctx context.Context, id int64) (Template, error) {
	t, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM sms_templates WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	return t, err
}

// GetTemplateByPurpose loads the template for an app and purpose.
func (s *Store) GetTemplateByPurpose(ctx context.Context, appID int64, purpose string) (Template, error) {
	t, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM sms_templates WHERE app_id = ? AND purpose = ?`, appID, purpose))
	if errors.Is(err, sql.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	return t, err
}

// ListTemplatesByApp returns templates ordered by purpose.
func (s *Store) ListTemplatesByApp(ctx context.Context, appID int64) ([]Template, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+templateColumns+` FROM sms_templates WHERE app_id = ? ORDER BY purpose`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Template
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTemplate validates and saves an edited template.
func (s *Store) UpdateTemplate(ctx context.Context, id int64, purpose, name, body string) (Template, error) {
	cur, err := s.GetTemplate(ctx, id)
	if err != nil {
		return Template{}, err
	}
	purpose, name, body, err = s.validateTemplate(ctx, cur.AppID, purpose, name, body)
	if err != nil {
		return Template{}, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sms_templates SET purpose = ?, name = ?, body = ?, updated_at = ? WHERE id = ?`,
		purpose, name, body, s.nowMs(), id)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Template{}, ErrConflict
		}
		return Template{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Template{}, ErrNotFound
	}
	return s.GetTemplate(ctx, id)
}

// DeleteTemplate removes a template. Existing jobs keep their snapshot fields.
func (s *Store) DeleteTemplate(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sms_templates WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
