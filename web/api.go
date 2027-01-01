package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/service"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func (s *Server) apiAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := s.clientIP(r)
		if s.authFails.blocked("api:"+ip) || s.authAll.blocked("global") {
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_requests", "message": "demasiados intentos de autenticación"})
			return
		}
		apiAuthFail := func() {
			s.authFails.record("api:" + ip)
			s.authAll.record("global")
		}
		key := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if key == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "missing_api_key", "message": "falta el encabezado X-API-Key"})
			return
		}
		app, err := s.st.GetAppByKeyHash(r.Context(), otp.HashToken(key))
		if errors.Is(err, store.ErrNotFound) {
			apiAuthFail()
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_api_key", "message": "API key inválida"})
			return
		}
		if err != nil {
			slog.Error("api auth lookup failed", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error", "message": "error interno"})
			return
		}
		if !app.IsActive {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "app_inactive", "message": "la app está desactivada"})
			return
		}
		ctx := context.WithValue(r.Context(), ctxAppKey, app)
		next(w, r.WithContext(ctx))
	}
}

func writeSvcError(w http.ResponseWriter, e *service.Error) {
	if e == nil {
		e = &service.Error{Status: 500, Code: "internal_error", Message: "error interno"}
	}
	status := e.Status
	if status == 0 {
		status = 500
	}
	payload := map[string]any{"error": e.Code, "message": e.Message}
	if e.RetryAfter > 0 {
		payload["retry_after_seconds"] = e.RetryAfter
	}
	if e.AttemptsRemaining != nil {
		payload["attempts_remaining"] = *e.AttemptsRemaining
	}
	if e.FailureCode != "" {
		payload["failure_code"] = e.FailureCode
	}
	if status >= 500 {
		slog.Error("api request failed", "code", e.Code, "error_status", status)
	}
	writeJSON(w, status, payload)
}

type sendBody struct {
	Phone     string `json:"phone"`
	Purpose   string `json:"purpose"`
	Reference string `json:"reference"`
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var body sendBody
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
		return
	}
	idem := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	res, e := s.svc.Send(r.Context(), service.SendInput{
		App: appFrom(r), Phone: body.Phone, Purpose: body.Purpose, Reference: body.Reference, IdempotencyKey: idem,
	})
	if e != nil {
		writeSvcError(w, e)
		return
	}
	status := http.StatusOK
	if res.Status != "sent" {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]any{
		"request_id":         res.RequestID,
		"status":             res.Status,
		"expires_in_seconds": res.ExpiresInSeconds,
	})
}

type verifyBody struct {
	RequestID string `json:"request_id"`
	Code      string `json:"code"`
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	var body verifyBody
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
		return
	}
	res, e := s.svc.Verify(r.Context(), service.VerifyInput{App: appFrom(r), RequestID: body.RequestID, Code: body.Code})
	if e != nil {
		writeSvcError(w, e)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"verified": true, "request_id": res.RequestID})
}

func (s *Server) handleRequestStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st, e := s.svc.GetRequestStatus(r.Context(), appFrom(r).ID, id)
	if e != nil {
		writeSvcError(w, e)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
