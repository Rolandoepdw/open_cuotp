package web

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

const sessionTTL = 7 * 24 * time.Hour

// peerIP returns the TCP peer address.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// clientIP resolves the real client IP. Forwarding headers are ignored by
// default (anti-spoofing); when TRUSTED_PROXY_HOPS=N is configured, the
// rightmost Nth X-Forwarded-For entry (appended by the trusted edge proxy)
// is used instead of the shared proxy peer IP (SEC-05).
func (s *Server) clientIP(r *http.Request) string {
	peer := peerIP(r)
	hops := s.cfg.TrustedProxyHops
	if hops <= 0 {
		return peer
	}
	parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	if len(parts) < hops {
		return peer
	}
	candidate := strings.TrimSpace(parts[len(parts)-hops])
	if net.ParseIP(candidate) == nil {
		return peer
	}
	return candidate
}

func firstHeaderValue(raw string) string {
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

func (s *Server) requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if strings.HasPrefix(strings.ToLower(s.cfg.PublicURL), "https://") {
		return true
	}
	return s.cfg.TrustedProxyHops > 0 && strings.EqualFold(firstHeaderValue(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if _, err := s.st.GetSession(r.Context(), c.Value); err == nil {
			redirect(w, r, "/")
			return
		}
	}
	data := s.baseData(r, nil, "Entrar", "")
	s.render(w, r, http.StatusOK, "page_login", data)
}

const maxLoginBody = 8 << 10

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	key := s.clientIP(r)
	data := s.baseData(r, nil, "Entrar", "")
	// Check the limiter before reading/allocating the body (locked requests
	// return 429 without reading it, SEC-06).
	if !s.login.reserve(key) {
		data["Error"] = "Demasiados intentos fallidos. Espera unos minutos antes de volver a intentar."
		s.render(w, r, http.StatusTooManyRequests, "page_login", data)
		return
	}
	if r.ContentLength > maxLoginBody {
		http.Error(w, "solicitud demasiado grande", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	if err := r.ParseForm(); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "solicitud demasiado grande", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "formulario inválido", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(r.PostForm.Get("username"))
	password := r.PostForm.Get("password")
	data["Username"] = username
	admin, err := s.st.AuthenticateAdmin(r.Context(), username, password)
	if errors.Is(err, store.ErrInvalidCredentials) {
		data["Error"] = "Usuario o contraseña incorrectos."
		s.render(w, r, http.StatusUnauthorized, "page_login", data)
		return
	}
	if err != nil {
		slog.Error("login failed", "err", err)
		data["Error"] = "No se pudo iniciar sesión en este momento."
		s.render(w, r, http.StatusInternalServerError, "page_login", data)
		return
	}
	s.login.reset(key)
	token, _, err := s.st.CreateSession(r.Context(), admin.ID, sessionTTL)
	if err != nil {
		slog.Error("create session failed", "err", err)
		data["Error"] = "No se pudo iniciar sesión en este momento."
		s.render(w, r, http.StatusInternalServerError, "page_login", data)
		return
	}
	http.SetCookie(w, s.sessionCookie(token, time.Now().Add(sessionTTL)))
	redirect(w, r, "/")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.st.DeleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, s.expiredCookie())
	s.redirectOK(w, r, "/login", "Sesión cerrada.")
}
