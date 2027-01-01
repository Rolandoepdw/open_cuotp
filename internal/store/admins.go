package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"golang.org/x/crypto/bcrypt"
)

var ErrInvalidCredentials = errors.New("invalid credentials")

// Admin is a dashboard administrator.
type Admin struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

// Session is a dashboard login session.
type Session struct {
	TokenHash string
	AdminID   int64
	CSRFToken string
	ExpiresAt int64
	CreatedAt int64
	Username  string
}

const (
	minPasswordLen   = 12
	maxPasswordBytes = 72 // bcrypt truncates beyond 72 bytes
)

var reservedPasswords = map[string]bool{
	"change-me-now": true, "changeme": true, "change-me": true,
	"password": true, "password123": true, "admin": true, "admin123": true,
	"opencuotp": true, "123456789012": true, "qwertyuiop12": true,
}

// ValidateAdminPassword applies the single-admin password policy used by
// bootstrap and password changes. It rejects known placeholders/defaults,
// requires at least 12 characters, and respects bcrypt's 72-byte limit.
func ValidateAdminPassword(username, password string) error {
	if len(password) < minPasswordLen {
		return errors.New("la contraseña debe tener al menos 12 caracteres")
	}
	if len([]byte(password)) > maxPasswordBytes {
		return errors.New("la contraseña no puede superar 72 bytes (límite de bcrypt)")
	}
	lower := strings.ToLower(strings.TrimSpace(password))
	if reservedPasswords[lower] || lower == strings.ToLower(strings.TrimSpace(username)) ||
		strings.Contains(lower, "opencuotp") || strings.HasPrefix(lower, "change-me") || strings.HasPrefix(lower, "changeme") {
		return errors.New("la contraseña es demasiado débil o es un valor de ejemplo; usa una frase larga y única")
	}
	return nil
}

// EnsureBootstrapAdmin creates the first admin from environment values when
// the admins table is empty. It returns true when an admin was created.
func (s *Store) EnsureBootstrapAdmin(ctx context.Context, username, password string) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins`).Scan(&count); err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" {
		username = "admin"
	}
	if err := ValidateAdminPassword(username, password); err != nil {
		return false, fmt.Errorf("ADMIN_PASSWORD inválida: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return false, err
	}
	now := s.nowMs()
	_, err = s.db.ExecContext(ctx, `INSERT INTO admins (username, password_hash, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		username, string(hash), now, now)
	if err != nil {
		return false, err
	}
	return true, nil
}

// AuthenticateAdmin checks a username/password pair.
func (s *Store) AuthenticateAdmin(ctx context.Context, username, password string) (Admin, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if len(password) == 0 || len([]byte(password)) > maxPasswordBytes {
		return Admin{}, ErrInvalidCredentials
	}
	var a Admin
	err := s.db.QueryRowContext(ctx, `SELECT id, username, password_hash, created_at, updated_at FROM admins WHERE username = ?`, username).
		Scan(&a.ID, &a.Username, &a.PasswordHash, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Admin{}, ErrInvalidCredentials
	}
	if err != nil {
		return Admin{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(password)) != nil {
		return Admin{}, ErrInvalidCredentials
	}
	return a, nil
}

// UpdateAdminPassword changes the password and revokes all sessions for it.
func (s *Store) UpdateAdminPassword(ctx context.Context, adminID int64, newPassword string) error {
	if err := ValidateAdminPassword("", newPassword); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE admins SET password_hash = ?, updated_at = ? WHERE id = ?`, string(hash), s.nowMs(), adminID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE admin_id = ?`, adminID)
		return err
	})
}

// CreateSession issues a new session token valid for ttl.
func (s *Store) CreateSession(ctx context.Context, adminID int64, ttl time.Duration) (string, Session, error) {
	token, hash := otp.GenerateSessionToken()
	now := s.nowMs()
	sess := Session{
		TokenHash: hash,
		AdminID:   adminID,
		CSRFToken: otp.GenerateCSRFToken(),
		ExpiresAt: now + ttl.Milliseconds(),
		CreatedAt: now,
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now)
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, admin_id, csrf_token, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		sess.TokenHash, sess.AdminID, sess.CSRFToken, sess.ExpiresAt, sess.CreatedAt)
	if err != nil {
		return "", Session{}, err
	}
	return token, sess, nil
}

// GetSession resolves a cookie token to an unexpired session.
func (s *Store) GetSession(ctx context.Context, token string) (Session, error) {
	if token == "" {
		return Session{}, ErrNotFound
	}
	hash := otp.HashToken(token)
	var sess Session
	err := s.db.QueryRowContext(ctx, `
		SELECT s.token_hash, s.admin_id, s.csrf_token, s.expires_at, s.created_at, a.username
		FROM sessions s JOIN admins a ON a.id = s.admin_id
		WHERE s.token_hash = ?`, hash).
		Scan(&sess.TokenHash, &sess.AdminID, &sess.CSRFToken, &sess.ExpiresAt, &sess.CreatedAt, &sess.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	if sess.ExpiresAt <= s.nowMs() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, hash)
		return Session{}, ErrNotFound
	}
	return sess, nil
}

// DeleteSession removes a session.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, otp.HashToken(token))
	return err
}
