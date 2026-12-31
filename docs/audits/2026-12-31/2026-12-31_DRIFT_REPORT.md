# 2026-12-31 — Drift Report — OpenCuOTP

## docs/design/opencuotp-v1.md

- **Failover tras el commit:** el diseño dice que el failover ocurre solo ante
  fallos antes de enviar (rechazo, timeout de aceptación, fallo explícito de
  envío, job expirado) y que «After commit the server never reassigns
  automatically»; el código reasigna tras `hub.Send(commit)==true` si llega
  `job_failed` durante la fase de resultado (`internal/pool/manager.go:517-522`,
  AUD-10). El propio diseño mezcla «explicit send failure» (que en el handshake
  ocurre después del commit) con la prohibición de reasignar tras el commit.
- **Dinero a 4 decimales:** el diseño define dinero en REAL con 4 decimales
  redondeado al escribir; la UI de Ajustes/App/SIM renderiza los campos
  editables con 2 decimales (`web/format.go:73,119,130,144`) y al guardar
  reescribe el valor redondeado (`settings.html`, `apps.html`,
  `device_detail.html`), perdiendo precisión (AUD-01).
- **Desglose de métricas por dispositivo:** el diseño lista «breakdowns by
  app/SIM/device»; la implementación solo tiene «Por app» y «Por línea»
  agrupado por SIM con el nombre del dispositivo
  (`internal/store/queries.go` `MetricsBySIM`, `web/templates/metrics.html`);
  no existe desglose/totalización por dispositivo.
- **Día calendario en la zona configurada:** el diseño define contadores
  diarios derivados de timestamps en el día calendario de `America/Havana`;
  `Settings.DayBounds` y las métricas producen una cubeta desplazada de 23 h y
  omiten la hora local 23:00–24:00 del día de inicio de DST (2026-03-08)
  (`internal/store/settings.go:183-191`, `web/handlers_metrics.go:64-72,104-113`,
  AUD-13).

## README.md

- **Reasignación tras commit:** «Solo se reasigna antes de que el commit haya
  sido encolado; después es ambiguo y no se reenvía» (líneas 54-55) no coincide
  con el failover por `job_failed` post-commit en
  `internal/pool/manager.go:517-522` (AUD-10).
- **Presupuesto diario:** «El presupuesto diario se comprueba con el costo
  global estimado (conservador)» (líneas 73-74) no coincide con
  `MaxEffectiveSMSCost`, que usa el máximo costo efectivo entre **todas** las
  SIM, incluidas inactivas/inelegibles (`internal/store/cost.go:29-42`); el
  mismo texto desactualizado aparece en `web/templates/settings.html:92`
  (AUD-06).
- **Reconciliación al reconectar:** «El worker reintenta y reconcilia por
  attempt_id al reconectar» (líneas 54-55) no cubre estados locales no
  terminales `accepted`/`committed`: `Wire.jobEvents` no emite nada para ellos y
  `recoverCommittedJobs` solo corre en `onCreate`, no al reconectar (AUD-16).

## internal/pool/README.md

- **Reserva/cupo diario:** el contrato exige para seleccionar SIM
  `inflightSim == 0`, `inflightDev < max_inflight`, cupo diario restante, y
  declara que la reserva se libera en todos los caminos; en el resultado
  ambiguo post-commit se libera la reserva con el job aún `queued`, y
  `SimUsageForRange` no cuenta jobs `queued`, por lo que otra asignación puede
  superar `daily_limit`/`max_inflight` (`internal/pool/manager.go:253-340,524-536`,
  AUD-02).
- **No reasignar tras commit:** «Tras `hub.Send(commit) == true`, timeout o
  desconexión devuelven pending y no se reasigna» no cubre `job_failed` en fase
  de resultado, que sí reasigna (`internal/pool/manager.go:517-522`, AUD-10).
- **Reserva de cuota de SIM en selección:** la invariante de cupo diario se
  apoya solo en `sent_at IS NOT NULL` (`internal/store/devices.go:528-549`),
  divergente del patrón de reserva `sent`+`queued` usado para app/global
  (`internal/store/queries.go:303-323`).

## internal/store/README.md

- **ExpireStale y jobs enviados/ambiguos:** «`ExpireStale` ... nunca degrada un
  job ya enviado» se cumple solo para `sent_at` ya escrito; marca como
  `failed/dispatch/expired` jobs `queued` cuyo intento ya está
  `committed`/`started` (y que el worker pudo enviar), y luego ignora
  SENT/DELIVERED tardíos (AUD-03).
- **Estado terminal de expirado antes de enviar:** el README describe
  `OTP pending vencidos → expired (o failed si el job falló en dispatch)`, pero
  el resultado observado depende de si `Verify` o `ExpireStale` corre primero
  (`expired`/410 vs `failed`/409, AUD-14).

## internal/service/README.md

- **Replay idempotente:** «Un replay nunca llama al dispatcher; un conflicto
  devuelve 409 idempotency_conflict» no se cumple tras cambiar
  `allowed_prefixes`: la validación de prefijo ocurre antes de
  `replayIfExists` y devuelve `400 disallowed_prefix`
  (`internal/service/service.go:125-149`, AUD-15).
- **Verify de solicitud sin SMS:** «solicitud sin SMS (`failed`) → 409
  otp_unavailable; expirado → 410 otp_expired» no es determinista para un OTP
  que vence sin enviarse; el orden `Verify`/`ExpireStale` cambia estado y código
  (AUD-14).

## web/README.md

- **Rango máximo de métricas:** «rango máximo 92 días» se incumple al cruzar el
  DST de primavera: `parseMetricsFilters` calcula `int(duration/24)+1` y admite
  93 días calendario sin aviso (`web/handlers_metrics.go:64-70`, AUD-13).
- **QR/código de emparejamiento:** «el código en claro solo se muestra en la
  respuesta que lo genera; recargar la página no lo expone» — al recargar el
  POST de creación/generación se re-ejecuta el handler y emite un código nuevo
  (y en rotar key invalida la mostrada); no hay PRG (`web/handlers_*.go`,
  AUD-11).
- **Tasa/embudo de métricas:** la convención documentada (solicitudes y
  verificadas por `created_at`; fallos de despacho por `created_at`) se cumple,
  pero la UI presenta «tasa de verificación» sin separar fallidos de despacho
  del denominador ni mostrar fila de fallidos en el embudo (`web/README.md` no
  define la etiqueta; AUD-21).

## android/README.md

- **Códigos crudos:** «Los códigos crudos se reportan como `result_code` /
  `receipt_code`» no se cumple si `DELIVERED`/`DELIVERY_FAILED` se procesa antes
  que `SENT`: el `sent_code` se pierde y `Wire.jobEvents` emite
  `result_code: 0` (`JobStore.kt:136-183`, `Wire.kt:43-67`, AUD-30).
- **Expiración con hora del servidor:** «Un `job_offer` vencido se rechaza
  usando la hora del servidor; nunca se envía un OTP expirado» no cubre
  `recoverCommittedJobs`, que corre en `onCreate` con `serverOffsetMs=0`
  (reloj del teléfono) antes de `welcome` (`WorkerService.kt:110-131,274,483-495`,
  AUD-17).
- **Replay de terminales (24 h, 500):** el README dice que se reenvían los
  estados terminales actualizados en las últimas 24 h; `listReplayable` ordena
  `updated_at ASC LIMIT 500`, por lo que con >500 filas se reenvían los más
  viejos y se omiten los más recientes (`JobStore.kt:205-217`, AUD-32).
- **Handshake/reconexión:** el README describe backoff y reconexión, pero no
  advierte que no hay timeout de handshake y `connecting=true` puede quedar
  permanente (`WorkerService.kt:100-108,276-301`, AUD-29).

## docs/egm/audit-brief.md

- **Origen de la clave OTP:** el brief menciona «`OTP_SECRET`/claves de
  cifrado en variables de entorno»; la implementación no lee `OTP_SECRET` en
  `internal/config/config.go` y genera/persiste `otp_secret` en SQLite
  (`app_secrets`) en `cmd/opencuotp/main.go:62` e `internal/store/store.go:135-156`.

## docs/egm/review-goldfish.md

- **Revisión previa de expiración con `server_time`:** la tabla addendum/Android
  #5 afirma que las comparaciones de expiración en recovery usan
  `serverNowMs()` (línea 29); en realidad `recoverCommittedJobs` corre antes de
  recibir `server_time` y usa el reloj local (AUD-17).
- **Rechazo de autenticación en UI:** Android #8 afirma que la UI muestra el
  rechazo y pide re-emparejar (línea 32); el estado «Token rechazado» solo vive
  en memoria (`WorkerLog.status`) y tras morir el proceso la UI vuelve a
  «Servicio detenido manualmente» (AUD-31).
