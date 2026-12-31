package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

// Settings is the single global policy row.
type Settings struct {
	SendingEnabled           bool
	AllowedPrefixes          string
	Timezone                 string
	OTPTTLSeconds            int
	OTPCodeDigits            int
	OTPMaxAttempts           int
	ResendCooldownSeconds    int
	MaxOTPPerRecipientPerDay int
	GlobalDailySMSLimit      int
	GlobalDailyBudgetCUP     float64
	SMSPriceSaldo            float64
	SaldoPriceCUP            float64
	AllowCrossAppFallback    bool
	UpdatedAt                int64
}

// PrefixList splits the allowed prefix setting.
func (s Settings) PrefixList() []string { return otp.ParsePrefixes(s.AllowedPrefixes) }

// Location loads the configured day-boundary timezone.
func (s Settings) Location() *time.Location {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		loc, _ = time.LoadLocation("America/Havana")
	}
	return loc
}

// ValidateSettings returns an error for values outside their safe ranges.
func ValidateSettings(in *Settings) error {
	prefixes := otp.ParsePrefixes(in.AllowedPrefixes)
	if len(prefixes) == 0 {
		return errors.New("debe indicar al menos un prefijo permitido (ej. +535)")
	}
	for _, p := range prefixes {
		ok := len(p) >= 2 && len(p) <= 7
		for i := 1; ok && i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				ok = false
			}
		}
		if !ok {
			return fmt.Errorf("prefijo inválido: %q", p)
		}
	}
	in.AllowedPrefixes = strings.Join(prefixes, ",")
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return errors.New("zona horaria inválida")
	}
	if in.OTPTTLSeconds < 30 || in.OTPTTLSeconds > 3600 {
		return errors.New("el TTL del OTP debe estar entre 30 y 3600 segundos")
	}
	if in.OTPCodeDigits < 4 || in.OTPCodeDigits > 8 {
		return errors.New("la longitud del código debe estar entre 4 y 8 dígitos")
	}
	if in.OTPMaxAttempts < 1 || in.OTPMaxAttempts > 20 {
		return errors.New("los intentos máximos deben estar entre 1 y 20")
	}
	if in.ResendCooldownSeconds < 0 || in.ResendCooldownSeconds > 86400 {
		return errors.New("el cooldown debe estar entre 0 y 86400 segundos")
	}
	if in.MaxOTPPerRecipientPerDay < 0 || in.MaxOTPPerRecipientPerDay > 100000 {
		return errors.New("el máximo por destinatario/día es inválido")
	}
	if in.GlobalDailySMSLimit < 0 || in.GlobalDailySMSLimit > 10_000_000 {
		return errors.New("el límite diario global de SMS es inválido")
	}
	if !validMoney(in.GlobalDailyBudgetCUP) || in.GlobalDailyBudgetCUP > 1e9 {
		return errors.New("el presupuesto diario global es inválido")
	}
	if !validMoney(in.SMSPriceSaldo) || in.SMSPriceSaldo > 1e6 {
		return errors.New("el precio del SMS en saldo debe ser un número mayor o igual a 0")
	}
	if !validMoney(in.SaldoPriceCUP) || in.SaldoPriceCUP > 1e9 {
		return errors.New("el valor del saldo en CUP debe ser un número mayor o igual a 0")
	}
	return nil
}

func validMoney(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// RoundMoney rounds to 4 decimals for stable storage and display.
func RoundMoney(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// GetSettings loads the settings row.
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var out Settings
	var send, fallback int
	err := s.db.QueryRowContext(ctx, `
		SELECT sending_enabled, allowed_prefixes, timezone, otp_ttl_seconds,
		       otp_code_digits, otp_max_attempts, resend_cooldown_seconds,
		       max_otp_per_recipient_per_day, global_daily_sms_limit,
		       global_daily_budget_cup, sms_price_saldo, saldo_price_cup,
		       allow_cross_app_fallback, updated_at
		FROM settings WHERE id = 1`).Scan(
		&send, &out.AllowedPrefixes, &out.Timezone, &out.OTPTTLSeconds,
		&out.OTPCodeDigits, &out.OTPMaxAttempts, &out.ResendCooldownSeconds,
		&out.MaxOTPPerRecipientPerDay, &out.GlobalDailySMSLimit,
		&out.GlobalDailyBudgetCUP, &out.SMSPriceSaldo, &out.SaldoPriceCUP,
		&fallback, &out.UpdatedAt,
	)
	if err != nil {
		return out, err
	}
	out.SendingEnabled = send != 0
	out.AllowCrossAppFallback = fallback != 0
	return out, nil
}

// UpdateSettings validates and saves the global settings row.
func (s *Store) UpdateSettings(ctx context.Context, in Settings) (Settings, error) {
	if err := ValidateSettings(&in); err != nil {
		return Settings{}, err
	}
	in.SMSPriceSaldo = RoundMoney(in.SMSPriceSaldo)
	in.SaldoPriceCUP = RoundMoney(in.SaldoPriceCUP)
	in.GlobalDailyBudgetCUP = RoundMoney(in.GlobalDailyBudgetCUP)
	_, err := s.db.ExecContext(ctx, `
		UPDATE settings SET
		  sending_enabled = ?, allowed_prefixes = ?, timezone = ?,
		  otp_ttl_seconds = ?, otp_code_digits = ?, otp_max_attempts = ?,
		  resend_cooldown_seconds = ?, max_otp_per_recipient_per_day = ?,
		  global_daily_sms_limit = ?, global_daily_budget_cup = ?,
		  sms_price_saldo = ?, saldo_price_cup = ?,
		  allow_cross_app_fallback = ?, updated_at = ?
		WHERE id = 1`,
		boolInt(in.SendingEnabled), in.AllowedPrefixes, in.Timezone,
		in.OTPTTLSeconds, in.OTPCodeDigits, in.OTPMaxAttempts,
		in.ResendCooldownSeconds, in.MaxOTPPerRecipientPerDay,
		in.GlobalDailySMSLimit, in.GlobalDailyBudgetCUP,
		in.SMSPriceSaldo, in.SaldoPriceCUP,
		boolInt(in.AllowCrossAppFallback), s.nowMs(),
	)
	if err != nil {
		return Settings{}, err
	}
	return s.GetSettings(ctx)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// EffectiveTTL resolves the app override or global default.
func (s Settings) EffectiveTTL(app *App) int {
	if app != nil && app.OTPTTLSeconds != nil {
		return *app.OTPTTLSeconds
	}
	return s.OTPTTLSeconds
}

// EffectiveMaxAttempts resolves the app override or global default.
func (s Settings) EffectiveMaxAttempts(app *App) int {
	if app != nil && app.OTPMaxAttempts != nil {
		return *app.OTPMaxAttempts
	}
	return s.OTPMaxAttempts
}

// DayBounds returns the UTC millisecond bounds of the local calendar day that
// contains t in the settings timezone.
func (s Settings) DayBounds(t time.Time) (startMs, endMs int64) {
	loc := s.Location()
	local := t.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1)
	return start.UnixMilli(), end.UnixMilli()
}
