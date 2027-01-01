package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(r)
	data := s.baseData(r, sess, "Ajustes", "settings")
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		slog.Error("load settings failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	data["S"] = settings
	data["CostPerSMS"] = store.EstimatedSMSCost(settings)
	s.render(w, r, http.StatusOK, "page_settings", data)
}

func (s *Server) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current, err := s.st.GetSettings(ctx)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	in := current
	fail := func(msg string) { s.redirectErr(w, r, "/settings", msg) }
	intField := func(name string) (int, bool) {
		v, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue(name)))
		if err != nil {
			fail("El campo " + name + " debe ser un número entero.")
			return 0, false
		}
		return v, true
	}
	floatField := func(name string) (float64, bool) {
		v, err := parseDecimal(r.PostFormValue(name))
		if err != nil {
			fail("El campo " + name + " debe ser un número válido.")
			return 0, false
		}
		return v, true
	}
	in.SendingEnabled = r.PostForm.Has("sending_enabled")
	in.AllowCrossAppFallback = r.PostForm.Has("allow_cross_app_fallback")
	in.AllowedPrefixes = r.PostFormValue("allowed_prefixes")
	in.Timezone = strings.TrimSpace(r.PostFormValue("timezone"))

	var ok bool
	if in.OTPTTLSeconds, ok = intField("otp_ttl_seconds"); !ok {
		return
	}
	if in.OTPCodeDigits, ok = intField("otp_code_digits"); !ok {
		return
	}
	if in.OTPMaxAttempts, ok = intField("otp_max_attempts"); !ok {
		return
	}
	if in.ResendCooldownSeconds, ok = intField("resend_cooldown_seconds"); !ok {
		return
	}
	if in.MaxOTPPerRecipientPerDay, ok = intField("max_otp_per_recipient_per_day"); !ok {
		return
	}
	if in.GlobalDailySMSLimit, ok = intField("global_daily_sms_limit"); !ok {
		return
	}
	if in.GlobalDailyBudgetCUP, ok = floatField("global_daily_budget_cup"); !ok {
		return
	}
	if in.SMSPriceSaldo, ok = floatField("sms_price_saldo"); !ok {
		return
	}
	if in.SaldoPriceCUP, ok = floatField("saldo_price_cup"); !ok {
		return
	}
	if _, err := s.st.UpdateSettings(ctx, in); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		s.redirectErr(w, r, "/settings", err.Error())
		return
	}
	s.redirectOK(w, r, "/settings", "Ajustes guardados.")
}

func (s *Server) handlePasswordUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if sess == nil {
		redirect(w, r, "/login")
		return
	}
	current := r.PostFormValue("current_password")
	newPass := r.PostFormValue("new_password")
	confirm := r.PostFormValue("confirm_password")
	if newPass != confirm {
		s.redirectErr(w, r, "/settings", "La nueva contraseña y su confirmación no coinciden.")
		return
	}
	if err := store.ValidateAdminPassword(sess.Username, newPass); err != nil {
		s.redirectErr(w, r, "/settings", err.Error())
		return
	}
	key := "pw:" + strconv.FormatInt(sess.AdminID, 10) + ":" + s.clientIP(r)
	if !s.pwChange.reserve(key) {
		s.redirectErr(w, r, "/settings", "Demasiados intentos fallidos. Espera unos minutos antes de volver a intentar.")
		return
	}
	if _, err := s.st.AuthenticateAdmin(r.Context(), sess.Username, current); err != nil {
		s.redirectErr(w, r, "/settings", "La contraseña actual no es correcta.")
		return
	}
	s.pwChange.reset(key)
	if err := s.st.UpdateAdminPassword(r.Context(), sess.AdminID, newPass); err != nil {
		s.redirectErr(w, r, "/settings", err.Error())
		return
	}
	http.SetCookie(w, s.expiredCookie())
	s.redirectOK(w, r, "/login", "Contraseña actualizada. Inicia sesión de nuevo.")
}
