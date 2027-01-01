// Package web wires the HTTP API, worker WebSocket/pairing endpoints and the
// embedded server-rendered dashboard.
package web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/config"
	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/pool"
	"github.com/Rolandoepdw/open_cuotp/internal/service"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

const sessionCookie = "ocu_session"

// revealItem is stored server-side; the browser only receives an opaque
// one-time token in an HttpOnly cookie (never in the URL, SEC-22).
type revealItem struct {
	adminID   int64
	targetID  int64
	kind      string
	value     string
	expiresAt time.Time
}

// revealStore keeps one-time secrets (new API keys and pairing codes) between
// the POST and the redirected GET so refreshing the page never re-executes a
// rotation/creation or re-exposes a secret.
type revealStore struct {
	mu    sync.Mutex
	items map[string]revealItem
}

func (rs *revealStore) put(adminID int64, kind string, targetID int64, value string, expiresAt time.Time) string {
	token := otp.NewID("rv")
	rs.mu.Lock()
	defer rs.mu.Unlock()
	now := time.Now()
	for k, it := range rs.items {
		if now.After(it.expiresAt) {
			delete(rs.items, k)
		}
	}
	rs.items[token] = revealItem{adminID: adminID, targetID: targetID, kind: kind, value: value, expiresAt: expiresAt}
	return token
}

func (rs *revealStore) take(token string, adminID int64, kind string, targetID int64) (string, bool) {
	if token == "" {
		return "", false
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	it, ok := rs.items[token]
	if !ok {
		return "", false
	}
	if time.Now().After(it.expiresAt) || it.adminID != adminID || it.kind != kind || it.targetID != targetID {
		return "", false
	}
	delete(rs.items, token)
	return it.value, true
}

// flashStore keeps short-lived server-side PRG messages keyed by an opaque
// one-time token so query parameters can never inject arbitrary toast text
// (SEC-15). Tokens are not sensitive; the message never travels in the URL.
type flashStore struct {
	mu    sync.Mutex
	items map[string]flashItem
}

type flashItem struct {
	msg       string
	isErr     bool
	expiresAt time.Time
}

func (fs *flashStore) put(msg string, isErr bool) string {
	token := otp.NewID("fl")
	fs.mu.Lock()
	defer fs.mu.Unlock()
	now := time.Now()
	for k, it := range fs.items {
		if now.After(it.expiresAt) {
			delete(fs.items, k)
		}
	}
	fs.items[token] = flashItem{msg: msg, isErr: isErr, expiresAt: now.Add(2 * time.Minute)}
	return token
}

func (fs *flashStore) take(token string, wantErr bool) string {
	if token == "" {
		return ""
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	it, ok := fs.items[token]
	if !ok {
		return ""
	}
	delete(fs.items, token)
	if time.Now().After(it.expiresAt) || it.isErr != wantErr {
		return ""
	}
	return it.msg
}

// Server holds HTTP dependencies.
type Server struct {
	cfg       config.Config
	st        *store.Store
	svc       *service.Service
	pool      *pool.Manager
	secret    []byte
	mux       *http.ServeMux
	tmpl      *template.Template
	login     *loginLimiter
	pair      *loginLimiter
	pairAll   *loginLimiter
	authFails *loginLimiter
	authAll   *loginLimiter
	pwChange  *loginLimiter
	reveals   *revealStore
	flashes   *flashStore
}

// New constructs the web server and parses embedded templates.
func New(cfg config.Config, st *store.Store, svc *service.Service, pm *pool.Manager, secret []byte) (*Server, error) {
	s := &Server{
		cfg: cfg, st: st, svc: svc, pool: pm, secret: secret,
		mux:       http.NewServeMux(),
		login:     &loginLimiter{attempts: map[string][]time.Time{}, max: loginMaxFails, window: loginWindow},
		pair:      &loginLimiter{attempts: map[string][]time.Time{}, max: pairMaxAttempts, window: time.Minute},
		pairAll:   &loginLimiter{attempts: map[string][]time.Time{}, max: pairGlobalMax, window: time.Minute},
		authFails: &loginLimiter{attempts: map[string][]time.Time{}, max: authFailMax, window: time.Minute},
		authAll:   &loginLimiter{attempts: map[string][]time.Time{}, max: authFailGlobalMax, window: time.Minute},
		pwChange:  &loginLimiter{attempts: map[string][]time.Time{}, max: loginMaxFails, window: loginWindow},
		reveals:   &revealStore{items: map[string]revealItem{}},
		flashes:   &flashStore{items: map[string]flashItem{}},
	}
	funcs := template.FuncMap{
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b },
		"mul": func(a, b int) int { return a * b },
		"div": func(a, b int) int {
			if b == 0 {
				return 0
			}
			return a / b
		},
		"seq":          seq,
		"pctInt":       pctInt,
		"barW":         barW,
		"maskPhone":    otp.MaskPhone,
		"initials":     initials,
		"formatFloat":  func(v float64) string { return fmt.Sprintf("%.2f", v) },
		"statusLabel":  statusLabel,
		"statusClass":  statusClass,
		"deviceStatus": deviceStatusLabel,
		"icon":         iconName,
	}
	tmpl, err := template.New("opencuotp").Funcs(funcs).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s.tmpl = tmpl
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	mux := s.mux
	mux.HandleFunc("GET /healthz", s.handleHealth)
	staticSub, err := fs.Sub(staticFS, "static")
	if err == nil {
		fileServer := http.FileServer(http.FS(staticSub))
		mux.Handle("GET /static/", cacheStatic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rel := strings.TrimPrefix(r.URL.Path, "/static/")
			if rel == "" || strings.HasSuffix(rel, "/") || !fs.ValidPath(rel) {
				http.NotFound(w, r)
				return
			}
			info, statErr := fs.Stat(staticSub, rel)
			if statErr != nil || info.IsDir() {
				http.NotFound(w, r)
				return
			}
			http.StripPrefix("/static/", fileServer).ServeHTTP(w, r)
		})))
	}

	// Auth.
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.requireAdmin(s.requireCSRF(s.handleLogout)))

	// Overview.
	mux.HandleFunc("GET /{$}", s.requireAdmin(s.handleOverview))
	mux.HandleFunc("GET /partials/overview", s.requireAdmin(s.handleOverviewPartial))

	// Apps and templates.
	mux.HandleFunc("GET /apps", s.requireAdmin(s.handleApps))
	mux.HandleFunc("POST /apps", s.requireAdmin(s.requireCSRF(s.handleAppCreate)))
	mux.HandleFunc("GET /apps/{id}", s.requireAdmin(s.handleAppDetail))
	mux.HandleFunc("POST /apps/{id}", s.requireAdmin(s.requireCSRF(s.handleAppUpdate)))
	mux.HandleFunc("POST /apps/{id}/rotate-key", s.requireAdmin(s.requireCSRF(s.handleAppRotateKey)))
	mux.HandleFunc("POST /apps/{id}/delete", s.requireAdmin(s.requireCSRF(s.handleAppDelete)))
	mux.HandleFunc("POST /apps/{id}/templates", s.requireAdmin(s.requireCSRF(s.handleTemplateCreate)))
	mux.HandleFunc("POST /templates/{id}", s.requireAdmin(s.requireCSRF(s.handleTemplateUpdate)))
	mux.HandleFunc("POST /templates/{id}/delete", s.requireAdmin(s.requireCSRF(s.handleTemplateDelete)))

	// Devices and SIMs.
	mux.HandleFunc("GET /devices", s.requireAdmin(s.handleDevices))
	mux.HandleFunc("GET /partials/devices", s.requireAdmin(s.handleDevicesPartial))
	mux.HandleFunc("POST /devices", s.requireAdmin(s.requireCSRF(s.handleDeviceCreate)))
	mux.HandleFunc("GET /devices/{id}", s.requireAdmin(s.handleDeviceDetail))
	mux.HandleFunc("GET /partials/devices/{id}", s.requireAdmin(s.handleDeviceLivePartial))
	mux.HandleFunc("GET /partials/devices/{id}/sims", s.requireAdmin(s.handleDeviceSimsPartial))
	mux.HandleFunc("GET /partials/devices/{id}/pairing", s.requireAdmin(s.handleDevicePairingPartial))
	mux.HandleFunc("POST /devices/{id}", s.requireAdmin(s.requireCSRF(s.handleDeviceUpdate)))
	mux.HandleFunc("POST /devices/{id}/pairing-code", s.requireAdmin(s.requireCSRF(s.handleDevicePairingCode)))
	mux.HandleFunc("POST /devices/{id}/pause", s.requireAdmin(s.requireCSRF(s.handleDevicePause)))
	mux.HandleFunc("POST /devices/{id}/resume", s.requireAdmin(s.requireCSRF(s.handleDeviceResume)))
	mux.HandleFunc("POST /devices/{id}/revoke", s.requireAdmin(s.requireCSRF(s.handleDeviceRevoke)))
	mux.HandleFunc("POST /sims/{id}", s.requireAdmin(s.requireCSRF(s.handleSimUpdate)))

	// Logs, metrics, settings.
	mux.HandleFunc("GET /logs", s.requireAdmin(s.handleLogs))
	mux.HandleFunc("GET /logs/{id}", s.requireAdmin(s.handleLogDetail))
	mux.HandleFunc("POST /logs/{id}/delete", s.requireAdmin(s.requireCSRF(s.handleLogDelete)))
	mux.HandleFunc("GET /metrics", s.requireAdmin(s.handleMetrics))
	mux.HandleFunc("GET /metrics/export.csv", s.requireAdmin(s.handleMetricsCSV))
	mux.HandleFunc("GET /settings", s.requireAdmin(s.handleSettings))
	mux.HandleFunc("POST /settings", s.requireAdmin(s.requireCSRF(s.handleSettingsUpdate)))
	mux.HandleFunc("POST /settings/password", s.requireAdmin(s.requireCSRF(s.handlePasswordUpdate)))

	// Public OTP API.
	mux.HandleFunc("POST /v1/otp/send", s.apiAuth(s.handleSend))
	mux.HandleFunc("POST /v1/otp/verify", s.apiAuth(s.handleVerify))
	mux.HandleFunc("GET /v1/otp/requests/{id}", s.apiAuth(s.handleRequestStatus))

	// Worker endpoints.
	mux.HandleFunc("POST /api/worker/pair", s.handleWorkerPair)
	mux.HandleFunc("GET /ws/worker", s.handleWorkerWS)

	// Fallback 404.
	mux.HandleFunc("/", s.handleNotFound)
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.recoverMW(s.securityHeaders(s.requestLog(s.mux)))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"online_devices": len(s.pool.Hub().OnlineIDs()),
		"time":           time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "ruta no encontrada"})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/ws/") || strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "ruta no encontrada"})
		return
	}
	s.notFound(w, r)
}

// notFound renders the styled standalone 404 page for admin/dashboard routes.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	data := map[string]any{"Title": "Página no encontrada"}
	_ = s.tmpl.ExecuteTemplate(w, "page_not_found", data)
}

// --- Rendering & helpers -----------------------------------------------------

func (s *Server) tf(r *http.Request) TF {
	loc, err := time.LoadLocation("America/Havana")
	if err != nil || loc == nil {
		loc = time.UTC
	}
	if st, err := s.st.GetSettings(r.Context()); err == nil {
		loc = st.Location()
	}
	return TF{Loc: loc, Now: time.Now()}
}

func (s *Server) baseData(r *http.Request, sess *store.Session, title, nav string) map[string]any {
	m := map[string]any{
		"Title":       title,
		"Nav":         nav,
		"TF":          s.tf(r),
		"Admin":       "",
		"CSRF":        "",
		"Flash":       s.flashes.take(r.URL.Query().Get("ok"), false),
		"FlashErr":    s.flashes.take(r.URL.Query().Get("err"), true),
		"OnlineCount": len(s.pool.Hub().OnlineIDs()),
	}
	if sess != nil {
		m["Admin"] = sess.Username
		m["CSRF"] = sess.CSRFToken
	}
	return m
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("render template failed", "template", name, "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func redirect(w http.ResponseWriter, r *http.Request, path string) {
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func withQuery(path, key, value string) string {
	u, err := url.Parse(path)
	if err != nil {
		return path
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Server) redirectOK(w http.ResponseWriter, r *http.Request, path, msg string) {
	token := s.flashes.put(msg, false)
	redirect(w, r, withQuery(path, "ok", token))
}

func (s *Server) redirectErr(w http.ResponseWriter, r *http.Request, path, msg string) {
	token := s.flashes.put(msg, true)
	redirect(w, r, withQuery(path, "err", token))
}

const revealCookie = "ocu_reveal"

func (s *Server) revealCookie(token string, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name: revealCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: int(time.Until(expires).Seconds()),
	}
}

func (s *Server) clearRevealCookie() *http.Cookie {
	return &http.Cookie{
		Name: revealCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode, Expires: time.Unix(0, 0), MaxAge: -1,
	}
}

func (s *Server) redirectWithReveal(w http.ResponseWriter, r *http.Request, path, token string, expires time.Time) {
	http.SetCookie(w, s.revealCookie(token, expires))
	redirect(w, r, path)
}

func (s *Server) takeReveal(w http.ResponseWriter, r *http.Request, sess *store.Session, kind string, targetID int64) string {
	if sess == nil {
		return ""
	}
	c, err := r.Cookie(revealCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	value, ok := s.reveals.take(c.Value, sess.AdminID, kind, targetID)
	http.SetCookie(w, s.clearRevealCookie())
	if !ok {
		return ""
	}
	return value
}

// --- Middleware --------------------------------------------------------------

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'")
		if s.requestIsHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic in http handler", "panic", rec, "path", r.URL.Path, "stack", string(debug.Stack()))
				if strings.HasPrefix(r.URL.Path, "/v1/") {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error", "message": "error interno"})
				} else {
					http.Error(w, "error interno", http.StatusInternalServerError)
				}
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") || strings.HasPrefix(r.URL.Path, "/ws/") || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		// Never log query strings (flash text is harmless, but keep logs tidy).
		slog.Info("http", "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	})
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

// --- Admin auth helpers ------------------------------------------------------

type ctxKey int

const (
	ctxSessionKey ctxKey = iota
	ctxAppKey
)

func sessionFrom(r *http.Request) *store.Session {
	sess, _ := r.Context().Value(ctxSessionKey).(*store.Session)
	return sess
}

func appFrom(r *http.Request) store.App {
	app, _ := r.Context().Value(ctxAppKey).(store.App)
	return app
}

func isHTMX(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true")
}

// redirectToLogin sends HTMX partial requests a full-page redirect header
// instead of a 303+login HTML that htmx would inject inside the live panel.
func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	redirect(w, r, "/login")
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || c.Value == "" {
			redirectToLogin(w, r)
			return
		}
		sess, err := s.st.GetSession(r.Context(), c.Value)
		if err != nil {
			http.SetCookie(w, s.expiredCookie())
			redirectToLogin(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), ctxSessionKey, &sess)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) requireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := sessionFrom(r)
		if sess == nil {
			http.Error(w, "no autorizado", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, "formulario demasiado grande", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "formulario inválido", http.StatusBadRequest)
			return
		}
		token := r.Header.Get("X-CSRF-Token")
		if token == "" {
			token = r.PostForm.Get("_csrf")
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) != 1 {
			slog.Warn("csrf rejected", "path", r.URL.Path)
			http.Error(w, "token CSRF inválido; recarga la página", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) sessionCookie(token string, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
	}
}

func (s *Server) expiredCookie() *http.Cookie {
	return &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode, Expires: time.Unix(0, 0), MaxAge: -1,
	}
}

// --- Login rate limiter ------------------------------------------------------

type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	max      int
	window   time.Duration
}

const (
	loginWindow       = 10 * time.Minute
	loginMaxFails     = 8
	pairMaxAttempts   = 20  // per minute and client IP
	pairGlobalMax     = 120 // per minute across all clients
	authFailMax       = 60  // invalid API/WS credentials per minute and client IP
	authFailGlobalMax = 300 // invalid API/WS credentials per minute globally
)

func (l *loginLimiter) limits() (int, time.Duration) {
	if l.max > 0 && l.window > 0 {
		return l.max, l.window
	}
	return loginMaxFails, loginWindow
}

func pruneTimes(list []time.Time, cutoff time.Time) []time.Time {
	kept := list[:0]
	for _, t := range list {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

func (l *loginLimiter) pruneKeyLocked(key string, now time.Time, window time.Duration) []time.Time {
	cutoff := now.Add(-window)
	if len(l.attempts) > 512 {
		for k, list := range l.attempts {
			kept := pruneTimes(list, cutoff)
			if len(kept) == 0 {
				delete(l.attempts, k)
			} else {
				l.attempts[k] = kept
			}
		}
	}
	kept := pruneTimes(l.attempts[key], cutoff)
	if len(kept) == 0 {
		delete(l.attempts, key)
	} else {
		l.attempts[key] = kept
	}
	return kept
}

// blocked reports whether the key is already at its failure limit.
func (l *loginLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	max, window := l.limits()
	kept := l.pruneKeyLocked(key, time.Now(), window)
	return len(kept) >= max
}

// record appends a failure timestamp for key.
func (l *loginLimiter) record(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, window := l.limits()
	now := time.Now()
	kept := l.pruneKeyLocked(key, now, window)
	l.attempts[key] = append(kept, now)
}

// reserve atomically records one attempt before the credential is checked.
// Concurrent attempts cannot slip past the limit because checking and recording
// happen under the same lock. Successful logins call reset to clear the counter.
func (l *loginLimiter) reserve(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	max, window := l.limits()
	now := time.Now()
	kept := l.pruneKeyLocked(key, now, window)
	if len(kept) >= max {
		return false
	}
	l.attempts[key] = append(kept, now)
	return true
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	delete(l.attempts, key)
	l.mu.Unlock()
}

// --- JSON helpers ------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("cuerpo JSON inválido")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("cuerpo JSON inválido")
	}
	return nil
}

// --- Small template helpers --------------------------------------------------

func seq(n int) []int {
	if n < 0 {
		n = 0
	}
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func pctInt(part, total int) int {
	if total <= 0 {
		return 0
	}
	v := part * 100 / total
	if v > 100 {
		v = 100
	}
	return v
}

func barW(part, total int) int {
	if total <= 0 {
		return 0
	}
	v := part * 1000 / total
	if v > 1000 {
		v = 1000
	}
	if v < 8 && part > 0 {
		v = 8
	}
	return v
}

func initials(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "?"
	}
	parts := strings.Fields(s)
	if len(parts) == 1 {
		r := []rune(parts[0])
		if len(r) > 1 {
			return strings.ToUpper(string(r[:2]))
		}
		return strings.ToUpper(string(r))
	}
	return strings.ToUpper(string([]rune(parts[0])[0]) + string([]rune(parts[1])[0]))
}

func iconName(name string) string { return name }

func deviceStatusLabel(status string) string {
	switch status {
	case "active":
		return "Activo"
	case "paused":
		return "Pausado"
	case "revoked":
		return "Revocado"
	case "pending":
		return "Sin emparejar"
	default:
		return status
	}
}

// statusLabel/statusClass map OTP and job statuses to Spanish labels/colors.
func statusLabel(status string) string {
	switch status {
	case "pending":
		return "Pendiente"
	case "queued":
		return "En cola"
	case "verified":
		return "Verificado"
	case "sent":
		return "Enviado"
	case "delivered":
		return "Entregado"
	case "expired":
		return "Expirado"
	case "locked":
		return "Bloqueado"
	case "failed":
		return "Fallido"
	case "active":
		return "Activo"
	case "paused":
		return "Pausado"
	case "revoked":
		return "Revocado"
	default:
		return status
	}
}

func statusClass(status string) string {
	switch status {
	case "verified", "delivered", "sent", "active":
		return "ok"
	case "pending", "queued", "paused":
		return "wait"
	case "expired", "locked", "failed", "revoked":
		return "bad"
	default:
		return "neutral"
	}
}
