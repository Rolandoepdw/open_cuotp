package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

type appListItem struct {
	App          store.App
	Templates    int
	HasTemplates bool
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func parseDecimal(raw string) (float64, error) {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, ",", "."))
	return strconv.ParseFloat(raw, 64)
}

func parseOptionalInt(raw string) (*int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Server) handleApps(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(r)
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		slog.Error("list apps failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	items := make([]appListItem, 0, len(apps))
	for _, a := range apps {
		tpls, _ := s.st.ListTemplatesByApp(ctx, a.ID)
		items = append(items, appListItem{App: a, Templates: len(tpls), HasTemplates: len(tpls) > 0})
	}
	data := s.baseData(r, sess, "Apps", "apps")
	data["Apps"] = items
	s.render(w, r, http.StatusOK, "page_apps", data)
}

func (s *Server) renderAppDetail(w http.ResponseWriter, r *http.Request, app store.App, newKey string, formErr string, status int) {
	ctx := r.Context()
	sess := sessionFrom(r)
	data := s.baseData(r, sess, app.Name, "apps")
	tpls, err := s.st.ListTemplatesByApp(ctx, app.ID)
	if err != nil {
		slog.Error("list templates failed", "err", err)
	}
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		slog.Error("load settings failed", "err", err)
	}
	data["App"] = app
	data["Templates"] = tpls
	data["Settings"] = settings
	data["NewAPIKey"] = newKey
	data["Error"] = formErr
	data["EffectiveTTL"] = settings.EffectiveTTL(&app)
	data["EffectiveAttempts"] = settings.EffectiveMaxAttempts(&app)
	data["GlobalTTL"] = settings.OTPTTLSeconds
	data["GlobalAttempts"] = settings.OTPMaxAttempts
	s.render(w, r, status, "page_app_detail", data)
}

func (s *Server) handleAppCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	name := strings.TrimSpace(r.PostFormValue("name"))
	app, key, err := s.st.CreateApp(r.Context(), name)
	if err != nil {
		s.redirectErr(w, r, "/apps", err.Error())
		return
	}
	exp := time.Now().Add(15 * time.Minute)
	token := s.reveals.put(sess.AdminID, "api_key", app.ID, key, exp)
	s.redirectWithReveal(w, r, fmt.Sprintf("/apps/%d", app.ID), token, exp)
}

func (s *Server) handleAppDetail(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	app, err := s.st.GetApp(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		slog.Error("get app failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	newKey := ""
	if sess := sessionFrom(r); sess != nil {
		newKey = s.takeReveal(w, r, sess, "api_key", app.ID)
	}
	s.renderAppDetail(w, r, app, newKey, "", http.StatusOK)
}

func (s *Server) handleAppUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	app, err := s.st.GetApp(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	back := "/apps/" + strconv.FormatInt(id, 10)
	name := strings.TrimSpace(r.PostFormValue("name"))
	ttl, err := parseOptionalInt(r.PostFormValue("otp_ttl_seconds"))
	if err != nil {
		s.redirectErr(w, r, back, "El TTL debe ser un número entero de segundos (o vacío para heredar).")
		return
	}
	attempts, err := parseOptionalInt(r.PostFormValue("otp_max_attempts"))
	if err != nil {
		s.redirectErr(w, r, back, "Los intentos máximos deben ser un número entero (o vacío para heredar).")
		return
	}
	limit, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("daily_sms_limit")))
	if err != nil || limit < 0 {
		s.redirectErr(w, r, back, "La cuota diaria de SMS debe ser un número entero mayor o igual a 0.")
		return
	}
	budget, err := parseDecimal(r.PostFormValue("daily_budget_cup"))
	if err != nil || budget < 0 {
		s.redirectErr(w, r, back, "El presupuesto diario debe ser un número mayor o igual a 0.")
		return
	}
	app.Name = name
	app.IsActive = r.PostForm.Has("is_active")
	app.OTPTTLSeconds = ttl
	app.OTPMaxAttempts = attempts
	app.DailySMSLimit = limit
	app.DailyBudgetCUP = budget
	if _, err := s.st.UpdateApp(ctx, app); err != nil {
		s.redirectErr(w, r, back, err.Error())
		return
	}
	s.redirectOK(w, r, back, "Cambios de la app guardados.")
}

func (s *Server) handleAppRotateKey(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	sess := sessionFrom(r)
	app, key, err := s.st.RotateAppKey(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.redirectErr(w, r, "/apps/"+strconv.FormatInt(id, 10), "No se pudo rotar la API key.")
		return
	}
	exp := time.Now().Add(15 * time.Minute)
	token := s.reveals.put(sess.AdminID, "api_key", app.ID, key, exp)
	s.redirectWithReveal(w, r, fmt.Sprintf("/apps/%d", app.ID), token, exp)
}

func (s *Server) handleAppDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	err = s.st.DeleteApp(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		msg := err.Error()
		if errors.Is(err, store.ErrConflict) {
			msg = "No se puede eliminar la app porque tiene historial de OTP; desactívala en su lugar."
		}
		s.redirectErr(w, r, "/apps/"+strconv.FormatInt(id, 10), msg)
		return
	}
	s.redirectOK(w, r, "/apps", "App eliminada.")
}

func (s *Server) handleTemplateCreate(w http.ResponseWriter, r *http.Request) {
	appID, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	back := "/apps/" + strconv.FormatInt(appID, 10)
	_, err = s.st.CreateTemplate(r.Context(), appID, r.PostFormValue("purpose"), r.PostFormValue("name"), r.PostFormValue("body"))
	if err != nil {
		msg := err.Error()
		if errors.Is(err, store.ErrConflict) {
			msg = "Ya existe una plantilla con ese purpose en esta app."
		}
		s.redirectErr(w, r, back, msg)
		return
	}
	s.redirectOK(w, r, back, "Plantilla creada.")
}

func (s *Server) handleTemplateUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	tpl, err := s.st.GetTemplate(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	back := "/apps/" + strconv.FormatInt(tpl.AppID, 10)
	_, err = s.st.UpdateTemplate(r.Context(), id, r.PostFormValue("purpose"), r.PostFormValue("name"), r.PostFormValue("body"))
	if err != nil {
		msg := err.Error()
		if errors.Is(err, store.ErrConflict) {
			msg = "Ya existe otra plantilla con ese purpose en esta app."
		}
		s.redirectErr(w, r, back, msg)
		return
	}
	s.redirectOK(w, r, back, "Plantilla actualizada.")
}

func (s *Server) handleTemplateDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	tpl, err := s.st.GetTemplate(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	back := "/apps/" + strconv.FormatInt(tpl.AppID, 10)
	if err := s.st.DeleteTemplate(r.Context(), id); err != nil {
		s.redirectErr(w, r, back, "No se pudo eliminar la plantilla.")
		return
	}
	s.redirectOK(w, r, back, "Plantilla eliminada.")
}
