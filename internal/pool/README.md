# internal/pool — contrato (EGM)

Conexiones WebSocket de workers, reservas de SIM, despacho y failover.

## Interface

- `NewManager(st) *Manager`; `SetTimings(accept, result, dispatchMax)`;
  `Run(ctx)` (limpieza de sockets vencidos y expiración de OTP/jobs);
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
  y en línea, `inflightSim == 0`, `inflightDev < max_inflight`, cupo diario restante,
  intervalo mínimo respetado. Niveles: titular (0) → pool (1) → otra app (2, solo si
  `AllowCrossAppFallback`). Orden: nivel, utilización, enviados, id.
- Reserva y selección son atómicas bajo `m.mu`; `release` se llama en todos los caminos.
- Handshake: se reasigna solo si la oferta no se acepta, se rechaza, falla el envío o el
  socket cae antes de encolar el commit. Tras `hub.Send(commit) == true`, timeout o
  desconexión devuelven `pending` y **no** se reasigna.
- `job_sent` fija `sms_jobs.sent_at`, `sim_id`, `device_id`, `is_fallback`, costos
  snapshot (vía `store.EffectiveSMSCost`) y limpia el cifrado OTP. Idempotente.
- Eventos tardíos sin waiter se procesan en `handleUnrouted`; `job_sent` tardío marca el
  job como enviado; `job_failed` tardío falla el job. Los recibos de entrega se aplican
  con reintentos cortos si el job aún está `queued`.
- El cuerpo del SMS nunca se registra en logs del servidor.

## Side Effects

Red (WebSockets), escrituras en `sms_attempts`, `sms_jobs`, `otp_requests`, `devices`,
`sims`. Pruebas con workers WebSocket reales en `internal/pool/pool_test.go`.
