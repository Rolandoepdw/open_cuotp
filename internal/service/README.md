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
  El replay se comprueba tras validar formatos y antes de políticas mutables
  (`allowed_prefixes`, cooldown, cuotas): cambiar los prefijos no rompe claves ya aceptadas.
- Orden de comprobaciones para una key nueva: app activa → formatos → prefijos →
  `sending_enabled` → plantilla (renderizada con TTL exacto en minutos) → cooldown
  destinatario → máx. OTP/destinatario/día → cuota diaria app → tope global SMS →
  presupuesto app → presupuesto global (costo máximo efectivo entre SIM elegibles).
- `Send` mantiene `sendMu` solo durante la creación (no durante la espera de red).
  Espera al dispatcher hasta `apiWait` o hasta que expire el OTP; si el resultado es
  ambiguo devuelve `pending` (HTTP 202 en `web`) sin marcar el OTP como fallido.
- `no_device`/`sending_disabled` se mapean a `503` y cualquier otro fallo de despacho a
  `502 send_failed`; el mensaje indica usar una nueva `Idempotency-Key`. La key queda
  terminal con ese fallo (replay devuelve el mismo error), alineado con la semántica de
  idempotencia. Los fallos `failed/dispatch` no consumen cooldown ni cupo del destinatario.
- `Verify` serializa con `verifyMu`: `verified` es idempotente; código correcto marca
  `verified`, limpia el cifrado y reconcilia el job `queued` si el SMS salió sin evento
  `SENT`; código incorrecto incrementa intentos; al llegar al máximo devuelve
  `429 too_many_attempts`; expirado → `410 otp_expired`; solicitud fallida en despacho →
  `409 otp_unavailable`. Un OTP vencido sin enviar es siempre `expired`/410, sin importar
  si `Verify` o `ExpireStale` corre primero.
- `GetRequestStatus` refleja un OTP vencido como `expired` aunque el ticker aún no haya
  persistido el cambio.

## Side Effects

Inserta OTP+job, encola un despacho en el pool, actualiza estado OTP. Las pruebas usan un
dispatcher falso (`internal/service/service_test.go`).
