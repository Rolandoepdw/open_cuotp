# internal/pool — contrato (EGM)

Conexiones WebSocket de workers, reservas de SIM, despacho y failover.

## Interface

- `NewManager(st) *Manager`; `SetTimings(accept, result, dispatchMax)`;
  `SetRetentionDays(days)` (`RETENTION_DAYS`, default 90); `Run(ctx)` (recupera jobs
  huérfanos al arrancar, limpia sockets vencidos, expira OTP/jobs y purga histórico).
  `ServeWS(w, r, device)`; `DisconnectDevice(id)`; `Hub()`.
- `Dispatch(DispatchRequest) <-chan Outcome` con `Outcome{Status: sent|failed|pending,
  FailureCode}`.
- Protocolo (JSON): servidor → `welcome`, `config`, `heartbeat_ack`, `job_offer`,
  `job_commit`. Worker → `hello`, `heartbeat`, `job_accept`, `job_reject`, `job_started`,
  `job_sent`, `job_failed`, `job_delivered`, `job_delivery_failed`.

## Invariants

- Una conexión activa por dispositivo; una conexión nueva reemplaza a la anterior.
- Un cliente que no envía nada durante `offlineAfter` (30 s, revisado cada 2 s) se cierra.
  `hello`/`heartbeat` actualizan telemetría; un heartbeat sin `sims` no altera las SIM.
- Selección: SIM activa, presente, con número, `daily_limit > 0`, dispositivo `active`
  y en línea, sin intento abierto en la SIM (`AttemptReservations.OpenBySim == 0`),
  `OpenByDevice < max_inflight`, cupo diario restante (`sent` + reservas abiertas <
  `daily_limit`) e intervalo mínimo respetado (`max(sent_at, último intento)`). Niveles:
  titular (0) → pool (1) → otra app (2, solo si `AllowCrossAppFallback`). Orden: nivel,
  utilización, enviados, id.
- `pickCandidate` + `CreateAttempt` corren bajo `m.mu`; las reservas viven en SQLite
  (intentos `offered/accepted/committed/started` de jobs `queued`) y no en mapas en
  memoria, por lo que sobreviven reconexiones y reinicios. Se liberan al marcar el
  intento `failed`/`sent` (o al fallar/expirar el job), nunca antes.
- Handshake: se reasigna solo **antes** de encolar `job_commit` (rechazo, timeout de
  aceptación, expiración pre-commit, `hub.Send(commit)==false`). Tras
  `hub.Send(commit)==true`: un `job_failed` es terminal para esa solicitud (sin failover
  a otra SIM); timeout/desconexión dejan el job `queued` ambiguo con su reserva retenida
  (`pending`), a la espera de un evento tardío o expiración con gracia de 10 min. Un
  `job_failed` con motivo `interrupted` se trata como ambiguo (no falla el OTP).
- `job_sent` fija `sms_jobs.sent_at`, `sim_id`, `device_id`, `is_fallback`, costos
  snapshot (vía `store.EffectiveSMSCost`) y limpia el cifrado OTP; también reconcilia un
  job `failed/dispatch/expired|interrupted|dispatch_timeout` si el SENT llega tarde.
  Idempotente. Un OTP ya `verified` reconcilia su job `queued` desde el intento ganador.
- Los eventos de worker se enrutan al waiter y se eliminan bajo el mismo lock
  (`routeWaiter`/`removeWaiter`); si el canal está lleno o el waiter ya no existe se
  procesan con `handleUnrouted` (no se pierden eventos). Los recibos de entrega se
  aplican con reintentos cortos si el job aún está `queued`; `markSent` reconcilia
  recibos almacenados antes del SENT.
- El cuerpo del SMS nunca se registra en logs del servidor.

## Side Effects

Red (WebSockets), escrituras en `sms_attempts`, `sms_jobs`, `otp_requests`, `devices`,
`sims`. Pruebas con workers WebSocket reales en `internal/pool/pool_test.go`.
