package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/pool"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func (s *Server) publicBaseURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return strings.TrimRight(s.cfg.PublicURL, "/")
	}
	scheme := "http"
	if s.requestIsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func toWSURL(base string) string {
	switch {
	case strings.HasPrefix(base, "https://"):
		return "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		return "ws://" + strings.TrimPrefix(base, "http://")
	default:
		return base
	}
}

type pairRequest struct {
	Code           string `json:"code"`
	Model          string `json:"model"`
	AndroidVersion string `json:"android_version"`
	AppVersion     string `json:"app_version"`
}

func (s *Server) handleWorkerPair(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.pair.reserve(ip) || !s.pairAll.reserve("global") {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_requests", "message": "demasiados intentos de emparejamiento; espera un minuto"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req pairRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "cuerpo JSON inválido"})
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "cuerpo JSON inválido"})
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_pairing_code", "message": "código de emparejamiento inválido o vencido"})
		return
	}
	token, tokenHash := otp.GenerateDeviceToken()
	updated, err := s.st.CompletePairing(r.Context(), otp.HashPairingCodeWithSecret(s.secret, req.Code), tokenHash, req.Model, req.AndroidVersion, req.AppVersion)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_pairing_code", "message": "código de emparejamiento inválido o vencido"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error", "message": "no se pudo completar el emparejamiento"})
		return
	}
	// Any previous socket for this device used the old token.
	s.pool.DisconnectDevice(updated.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":                  updated.ID,
		"device_name":                updated.Name,
		"device_token":               token,
		"ws_url":                     toWSURL(s.publicBaseURL(r)) + "/ws/worker",
		"heartbeat_interval_seconds": int(pool.DefaultHeartbeatInterval.Seconds()),
	})
}

func (s *Server) handleWorkerWS(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if s.authFails.blocked("ws:"+ip) || s.authAll.blocked("global") {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_requests", "message": "demasiados intentos de autenticación"})
		return
	}
	wsAuthFail := func() {
		s.authFails.record("ws:" + ip)
		s.authAll.record("global")
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		wsAuthFail()
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "message": "token de dispositivo requerido"})
		return
	}
	token := strings.TrimSpace(auth[len("Bearer "):])
	if token == "" {
		wsAuthFail()
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "message": "token de dispositivo requerido"})
		return
	}
	dev, err := s.st.DeviceByTokenHash(r.Context(), otp.HashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		wsAuthFail()
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "message": "token de dispositivo inválido"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error", "message": "error interno"})
		return
	}
	if dev.Status == "revoked" {
		wsAuthFail()
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "device_revoked", "message": "dispositivo revocado"})
		return
	}
	s.pool.ServeWS(w, r, dev)
}
