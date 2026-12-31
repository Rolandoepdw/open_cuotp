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

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if first := strings.TrimSpace(strings.Split(xff, ",")[0]); first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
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

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulario inválido", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(r.PostForm.Get("username"))
	password := r.PostForm.Get("password")
	key := clientIP(r)
	data := s.baseData(r, nil, "Entrar", "")
	data["Username"] = username
	if !s.login.allow(key) {
		data["Error"] = "Demasiados intentos fallidos. Espera unos minutos antes de volver a intentar."
		s.render(w, r, http.StatusTooManyRequests, "page_login", data)
		return
	}
	admin, err := s.st.AuthenticateAdmin(r.Context(), username, password)
	if errors.Is(err, store.ErrInvalidCredentials) {
		s.login.fail(key)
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
	redirect(w, r, withFlash("/login", "ok", "Sesión cerrada."))
}
