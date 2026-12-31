# internal/service — contrato (EGM)

Reglas de negocio OTP sobre `store.Store` + un `Dispatcher` (normalmente `pool.Manager`).

## Interface

- `New(st, disp, secret) *Service`; `SetAPIWait(d)`.
- `Send(ctx, SendInput) (SendResult, *Error)` — `App` autenticada, `Phone`, `Purpose`,
  `Reference`, `IdempotencyKey`.
- `Verify(ctx, VerifyInput) (VerifyResult, *Error)` — `App`, `RequestID`, `Code`.
- `GetRequestStatus(ctx, appID, requestID) (RequestStatus, *Error)`.
- `Error{Status, Code, Message, RetryAfter, AttemptsRemaining, FailureCode}`.

## Invariants

- `Send` es idempotente por `(app_id, IdempotencyKey)`; el fingerprint es teléfono+purpose.
  Un replay nunca llama al dispatcher; un conflicto devuelve `409 idempotency_conflict`.
- Orden de comprobaciones para una key nueva: app activa → formatos → prefijos →
  `sending_enabled` → plantilla → cooldown destinatario → máx. OTP/destinatario/día →
  cuota diaria app → tope global SMS → presupuesto app → presupuesto global.
- `Send` mantiene `sendMu` solo durante la creación (no durante la espera de red).
  Espera al dispatcher hasta `apiWait` o hasta que expire el OTP; si el resultado es
  ambiguo devuelve `pending` (HTTP 202 en `web`) sin marcar el OTP como fallido.
- `no_device` se mapea a `503`; cualquier otro fallo de despacho a `502 send_failed`.
- `Verify` serializa con `verifyMu`: `verified` es idempotente; código correcto marca
  `verified` y limpia el cifrado; código incorrecto incrementa intentos; al llegar al
  máximo devuelve `429 too_many_attempts`; expirado → `410 otp_expired`; solicitud sin
  SMS (`failed`) → `409 otp_unavailable`.
- `GetRequestStatus` refleja un OTP vencido como `expired` aunque el ticker aún no haya
  persistido el cambio.

## Side Effects

Inserta OTP+job, encola un despacho en el pool, actualiza estado OTP. Las pruebas usan un
dispatcher falso (`internal/service/service_test.go`).
