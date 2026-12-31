# Auditoría OpenCuOTP — 2026-12-31

**Commit auditado:** `a38a039` (`docs: record overview spacing fix and production verification`), base de código `77c6e79` + commits posteriores de documentación/UI.
**Fecha:** 31 de diciembre de 2026.
**Tipo:** auditoría adversarial de solo lectura, enfocada en lógica de negocio,
funcionamiento, casos extremos, estados, concurrencia, costos/cuotas, métricas,
UI/UX funcional y fiabilidad del worker Android.
**Fuera de alcance:** temas de seguridad (autenticación/autorización como
propiedad de seguridad, sesiones/cookies, CSRF/XSS, cabeceras, secretos, cadena
de suministro). Quedan para revisiones dedicadas.
**Restricciones respetadas:** sin commits, sin cambios en código fuente, sin
SMS reales, sin mutaciones en producción ni en teléfonos.

## Resumen ejecutivo

> **BLUF:** El flujo feliz funciona y la suite existente está en verde, pero la
> auditoría encontró **2 hallazgos P1**, **12 hallazgos P2** y **19 hallazgos
> P3** en lógica de negocio y bordes de estado. Los riesgos más relevantes son
> el handshake WebSocket del worker que puede quedarse colgado para siempre sin
> timeout, el redondeo silencioso de tarifas al guardar formularios, la pérdida
> de reservas/estado cuando un envío queda ambiguo o expira, el consumo de
> cooldown/cuota diaria por envíos fallidos, y carreras de eventos en el pool.
> No se aplicó ningún arreglo; cada hallazgo incluye evidencia reproducible y
> dirección recomendada.

- **Revisión Goldfish (EGM, contexto fresco):** cuatro revisores adversariales
  independientes (core/servicio/store, pool/protocolo/API, web/dashboard,
  worker Android) más revisión del Elefante y sondas empíricas en copias
  temporales. Informes completos en `evidence/reviews/`.
- **Línea base:** `go test -count=1 ./...` → todos los paquetes `ok`;
  `go vet ./...` → limpio; `GET /healthz` de producción → HTTP 200 con
  `online_devices: 2` (solo lectura). Evidencia en `evidence/`.
- **Repositorio:** solo se añadió `docs/audits/2026-12-31/`; no se modificó
  código de la aplicación ni se creó ningún commit.

### Conteo por severidad

| Severidad | Cantidad | IDs |
|---|---|---|
| P0 bloqueante | 0 | — |
| P1 grave | 2 | AUD-01, AUD-29 |
| P2 moderado | 12 | AUD-02 … AUD-12, AUD-17 |
| P3 menor | 19 | AUD-13 … AUD-16, AUD-18 … AUD-28, AUD-30 … AUD-33 |
| **Total** | **33** | |

### Hallazgos más importantes

0. **AUD-29 (P1):** el cliente WebSocket del worker no tiene timeout de
   handshake; un TCP/TLS stall deja `connecting=true` para siempre y el worker
   no reconecta ni con cambio de red ni reabriendo la app.
1. **AUD-01 (P1):** guardar Ajustes/App/SIM redondea a 2 decimales los campos
   de dinero aunque el modelo usa 4; en producción `5.5556` se convierte
   silenciosamente en `5.56` y el costo por SMS cambia de 11.11 a 11.12 CUP.
2. **AUD-02 (P2):** tras un resultado ambiguo post-commit se libera la reserva
   de SIM y el job sigue `queued`; el siguiente envío puede reutilizar la misma
   SIM y superar `daily_limit` y `max_inflight`.
3. **AUD-03 (P2):** `ExpireStale` falla jobs `queued` con intento
   `committed/started`; un `job_sent` tardío se descarta y la API puede
   responder `200 sent` con job/OTP `failed` y sin costo.
4. **AUD-04 / AUD-05 (P2):** los fallos de despacho (`503 no_device`, etc.)
   consumen cooldown y cuota diaria del destinatario pese a no enviar SMS, y
   dejan la `Idempotency-Key` atascada para siempre sin indicar usar una nueva.
5. **AUD-07 (P2):** una plantilla válida al guardar puede romper todos los
   envíos (`500 template_invalid`) tras cambiar dígitos o TTL.
6. **AUD-08 / AUD-09 / AUD-10 (P2):** carreras/pérdidas de eventos del worker
   (`routeWaiter`), `sweepStaleSending` que convierte un envío ambiguo en
   fallo definitivo, y failover tras `job_failed` post-commit que contradice la
   invariante documentada de no reasignar tras el commit.

## Metodología y evidencia

- Se cargaron las skills `ub-mode` y `skill-router`; se siguieron las prácticas
  de `ub-mode` (reproducir con prueba antes de afirmar, mantener registro de
  acciones) y de EGM (revisores Goldfish de contexto fresco + informe anotado).
- Las sondas se escribieron y ejecutaron **solo en copias temporales** del
  repositorio (fuera de `C:\Rolando\AProjects\open_cuotp`); las fuentes se
  guardan como `.txt` en `evidence/probes/` para no afectar `go test ./...`.
- Cada hallazgo indica si es **VERIFIED** (reproducido con prueba/salida/evidencia
  concreta) o **SUSPECTED** (razonado desde el código sin reproducción directa).
- Detalle de comandos, salidas y archivos en `evidence/README.md`.

---

## Hallazgos P1

### AUD-01 — P1 — VERIFIED — Los formularios de Ajustes/App/SIM truncan el dinero a 2 decimales y lo guardan redondeado

**Ubicación:** `web/templates/settings.html:91,96,101`; `web/templates/apps.html:201`;
`web/templates/device_detail.html:59,63`; `web/format.go:73,119,130,144`;
`internal/store/settings.go:100-103,131-137`; `web/static/js/app.js:154-171`.

**Impacto:** el modelo y la base guardan dinero con 4 decimales (`RoundMoney`),
pero los inputs editables usan `%.2f` y los formularios reenvían **todos** los
campos al guardar. En producción la tarifa configurada es `saldo_price_cup =
5.5556` (2 saldo × 5.5556 = 11.1112 CUP/SMS), pero el input muestra `5.56`.
Guardar cualquier ajuste no relacionado (p. ej. activar/desactivar envío o
cambiar el cooldown) escribe `5.56` en la base y cambia el costo futuro a
11.12 CUP/SMS. El mismo defecto afecta `sms_price_saldo`,
`global_daily_budget_cup`, `daily_budget_cup` de app y los overrides de SIM.
La vista previa JS enmascara la inconsistencia usando el valor ya redondeado.

**Reproducción / evidencia:** sonda `TestProbeSettingsFormTruncatesMoneyPrecision`
en copia temporal (`evidence/probes-output.txt`):

```
PROBE stored saldo_price_cup=5.5556 rendered input value="5.56"; stored sms_price_saldo=2 rendered value="2.00"
PROBE after saving form: saldo_price_cup=5.56 (was 5.5556) cost_per_sms=11.12
PROBE app daily_budget_cup stored=11.1112 rendered="11.11"
PROBE sim id=1 sms_cost_saldo_override stored=5.5556 rendered="5.56"
```

**Dirección recomendada (no aplicada):** renderizar inputs de dinero con la
precisión almacenada (4 decimales o formato exacto) y mantener 2 decimales solo
en textos de visualización; añadir prueba de ida y vuelta del formulario sin
cambios.

### AUD-29 — P1 — VERIFIED — El handshake WebSocket del worker no tiene timeout: puede quedar `connecting=true` para siempre

**Ubicación:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:100-108,245-261,276-320,569-607`.

**Impacto:** el `OkHttpClient` del worker usa `connectTimeout=15s`,
`readTimeout=0` (sin timeout) y `pingInterval=20s`. En una conexión WebSocket,
`connectTimeout` no acota el handshake HTTP/1.1 upgrade ni el handshake TLS; si
el servidor/red acepta el TCP y se cuelga sin responder el upgrade, OkHttp no
invoca `onOpen` ni `onFailure` (reproducido hasta 26 s en JVM con OkHttp 4.12.0,
la misma configuración de la app). El worker queda con `connecting=true`; a
partir de ahí `ensureConnection()` retorna temprano (`if (connected ||
connecting) return`), el callback de red `onAvailable` llama a
`ensureConnection()` pero también retorna, y abrir la app/`onStartCommand`
tampoco recupera. El dispositivo queda fuera de línea hasta togglear el
servicio/forzar parada/recrear proceso. Además, `socket =
httpClient.newWebSocket(...)` asigna el handle después de encolar; si OkHttp
invoca `onFailure` muy rápido (p. ej. rechazo de cleartext), el guard
`webSocket !== socket` descarta el callback y deja `connecting=true`
(SUSPECTED, misma área). Esto coincide con la desconexión que no reconectó
hasta abrir la app reportada en el brief.

**Reproducción / evidencia:** pruebas Java JVM en copia temporal con OkHttp
4.12.0 y el builder exacto (`evidence/probes/WsHandshakeHangTest.java`,
`WssHandshakeHangTest.java`; informe `evidence/reviews/goldfish-android.md`):

```
mode=app observe=8s finished=false event=NONE
mode=app observe=26s finished=false event=NONE     (past connectTimeout 15s AND pingInterval 20s)
mode=read5 observe=8s finished=true event=onFailure@5109ms: SocketTimeoutException
mode=call5 observe=8s finished=true event=onFailure@5065ms: InterruptedIOException
wss tls-stall (connectTimeout=2s, readTimeout=0): finished=false event=NONE
```

**Dirección recomendada (no aplicada):** acotar la fase de handshake con un
watchdog/tiempo máximo controlado por el worker (sin cortar el WebSocket ya
establecido) que resetee `connecting` y reintente; asignar/cerrar el socket
bajo el mismo lock que usan los callbacks para no perder fallos inmediatos;
validar con un harness de handshake colgado.

---

## Hallazgos P2

### AUD-02 — P2 — VERIFIED — Un resultado ambiguo post-commit libera la reserva de SIM; se puede exceder `daily_limit` y `max_inflight`

**Ubicación:** `internal/pool/manager.go:253-340,524-536,580-633`;
`internal/store/devices.go:528-549`; contraste en `internal/store/queries.go:303-323`;
`internal/store/README.md`/`internal/pool/README.md` (invariantes de reserva).

**Impacto:** cuando un job queda ambiguo tras `hub.Send(commit)==true` (timeout de
resultado o desconexión), `dispatch` llama a `release(simID, devID)` y devuelve
`OutcomePending` (HTTP 202), pero el job sigue `queued` y el worker puede
enviarlo. `pickCandidate` solo mira `SimUsageForRange` (jobs con `sent_at`) y
los mapas en memoria ya liberados, así que puede ofrecer otro job a la misma
SIM aunque el primero esté pendiente. Resultado verificado: con
`daily_limit=1` y `max_inflight=1` se enviaron 2 SMS por la misma SIM. También
se rompe la serialización por SIM/`max_inflight` y la protección de ráfagas.

**Reproducción / evidencia:** sonda `TestProbeAmbiguousJobReleasesSimReservationAndBreaksDailyLimit`
(`evidence/probes-output.txt`):

```
PROBE after ambiguous job1: job1.status=queued ...
PROBE daily_limit=1 sim usage after both sent: sent=2 (limit 1) job1=sent job2=sent
```

**Dirección recomendada (no aplicada):** contar jobs `queued` con intento
asignado a la SIM en la selección/cupo diario (o reservar cuota en DB por
intento) y mantener la reserva de `inflight` hasta que el intento ambiguo se
resuelva o expire.

### AUD-03 — P2 — VERIFIED — `ExpireStale` falla jobs con intento `committed`/`started` (o verificados); se pierden SENT/DELIVERED tardíos, costo y consistencia de la API

**Ubicación:** `internal/store/otp_jobs.go:407-416,426-448,474-495,499-525`;
`internal/pool/manager.go:510-516,580-614,674-720`; `internal/service/service.go:405-411,474-478`.

**Impacto:** `ExpireStale` (cada 20 s) marca como fallidos todos los intentos
abiertos y los jobs `queued` cuyo OTP venció, sin distinguir si el intento ya
estaba `committed`/`started` (el worker pudo haber entregado el SMS al radio) o
si el OTP ya fue verificado. Después, `MarkAttemptSent`/`MarkJobSent` no
actualizan (`WHERE status NOT IN ('sent','failed')` / `WHERE status='queued'`) y
los recibos `job_delivered` no aplican (requieren `sent`). Consecuencias:
- un SMS entregado al usuario queda como `failed/dispatch/expired`, sin
  `sent_at` ni costo, y `POST /v1/otp/verify` responde `409 otp_unavailable`;
- si `ExpireStale` corre entre `MarkAttemptSent` y `MarkJobSent`, el despacho
  devuelve `OutcomeSent` y la API responde **200 `sent`** mientras el job/OTP
  quedan `failed` y sin costo;
- un OTP verificado con job aún `queued` puede terminar `status:"verified"` +
  `send_status:"failed"` y sin gasto contabilizado.

**Reproducción / evidencia:**

- Sonda `TestProbeExpireStaleWhileCommittedOrStarted` (`evidence/probes-output.txt`):
  para `accepted`, `committed` y `started`, tras `ExpireStale` el job queda
  `failed/dispatch/expired`, el intento `failed/expired`, y
  `late MarkJobSent changed=false late MarkAttemptSent changed=false`.
- Sondas del revisor pool `TestProbeExpireStaleVsLateSent` y
  `TestProbeVerifiedQueuedJobFailedAtExpiry` (`evidence/goldfish-pool-probes.log`):
  `outcome={Status:sent ...} job.status=failed ... cost_cup=<nil> otp.status=failed`
  y `verified OTP after ExpireStale: status=verified send_status=failed`.

**Dirección recomendada (no aplicada):** no expirar jobs con intento
`committed`/`started` (dejarlos ambiguos hasta reconciliación/ventana), permitir
que un SENT/DELIVERED tardío reconcilie un job fallido por `expired` con
snapshot de costo, y no fallar jobs cuyo OTP ya está `verified`; añadir pruebas
de la carrera `ExpireStale` vs `markSent`.

### AUD-04 — P2 — VERIFIED — Los fallos de despacho antes de enviar consumen el cooldown y la cuota diaria del destinatario

**Ubicación:** `internal/store/otp_jobs.go:529-544,452-471`;
`internal/service/service.go:170-199`.

**Impacto:** `LastOTPRequestTime` y `CountOTPRequestsByPhoneInRange` cuentan
todas las filas de `otp_requests`, incluidas las que terminaron en
`status='failed'` por `503 no_device`/`sending_disabled` o `502`. Aunque no se
envió ningún SMS: (1) un reintento inmediato con nueva key recibe `429 cooldown`
(el valor por defecto es 60 s); (2) cada fallo consume un cupo de
`max_otp_per_recipient_per_day` (10/día en producción; con 1/día bloquea todo el
día). Es inconsistente con las cuotas de app/global, que solo cuentan
`sent`+`queued`. En producción los dos `503 no_device` documentados en el brief
quedaron persistidos como fallidos y afectan estos contadores.

**Reproducción / evidencia:** sondas `TestProbeFailedDispatchConsumesCooldown`
y `TestProbeFailedDispatchConsumesRecipientDailyLimit`
(`evidence/probes-output.txt`):

```
PROBE second send after failed dispatch: cooldown: espera 60 s antes de reenviar a este número
PROBE third send after two 503 failures: recipient_daily_limit: el destinatario alcanzó el máximo de OTP por hoy
```

**Dirección recomendada (no aplicada):** excluir de cooldown/cuota de
destinatario las solicitudes cuyo job falló en etapa `dispatch` (o separar el
límite anti-ráfaga del cupo de OTP realmente emitidos) y documentar la política.

### AUD-05 — P2 — VERIFIED — `503` de despacho deja la `Idempotency-Key` atascada para siempre y el mensaje no indica usar una nueva

**Ubicación:** `internal/service/service.go:300-306,326-364`;
`internal/service/service_test.go:258-272` (prueba existente que codifica el replay).

**Impacto:** si la primera llamada termina en `503 no_device` o
`sending_disabled`, el job queda `failed` con `sent_at IS NULL` y
`replayIfExists` devuelve ese mismo `503` indefinidamente al repetir la key,
aunque los teléfonos vuelvan a estar en línea y el payload sea idéntico. El
mensaje del 503 no dice «usa una nueva Idempotency-Key» (el 502 sí lo dice), así
que un cliente idempotente queda atrapado; además, reintentar con nueva key
choca con el cooldown/cuota de AUD-04. La prueba existente
`TestVerifyLockExpiryAndFailedDispatch` confirma que este replay es intencional
hoy, pero la guía de recuperación es incompleta.

**Reproducción / evidencia:** sonda `TestProbeIdempotencyStuckAfterNoDevice`
(`evidence/probes-output.txt`):

```
PROBE first call: no_device: no hay teléfonos disponibles para enviar
PROBE replay after pool recovered: no_device: no hay teléfonos disponibles para enviar (message="no hay teléfonos disponibles para enviar", calls=1)
PROBE new key after recovery: res={... Status:sent ...} err=<nil> calls=2
```

**Dirección recomendada (no aplicada):** decisión de producto/contrato:
liberar/reintentar la key cuando el job falló antes de enviar, o mantenerla
terminal pero documentar y devolver explícitamente «usa una nueva
Idempotency-Key» en 503 y en el README; alinear la prueba existente.

### AUD-06 — P2 — VERIFIED — `MaxEffectiveSMSCost` incluye overrides de SIM inactivas/inelegibles y bloquea presupuestos con falsos 429

**Ubicación:** `internal/store/cost.go:29-42`; `internal/store/devices.go:413-428`;
`internal/service/service.go:222-238`.

**Impacto:** la reserva de presupuesto toma el máximo costo efectivo entre
**todas** las SIM (incluidas inactivas, ausentes, de dispositivos
pausados/revocados, o titulares de otra app cuando el fallback cruzado está
desactivado). Una SIM inactiva con override alto hace que una app con
presupuesto suficiente para su SIM elegible reciba `429 app_budget_exceeded` o
`global_budget_exceeded` aunque nunca pueda rutear por esa SIM.

**Reproducción / evidencia:** sonda del revisor core
`TestProbeInactiveSIMOverrideBlocksBudget` (`evidence/goldfish-core-probes.log`,
informe `evidence/reviews/goldfish-core.md`): SIM activa titular a 1 CUP con
presupuesto de 50 CUP, más una SIM inactiva/ausente con override 100 CUP y
`allow_cross_app_fallback=false` → el envío devuelve `app_budget_exceeded`.

**Dirección recomendada (no aplicada):** calcular el costo de reserva solo con
las SIM potencialmente elegibles para la app bajo la configuración vigente (o
al menos excluir inactivas/ausentes/no elegibles).

### AUD-07 — P2 — VERIFIED — Una plantilla guardada puede invalidarse y romper todos los envíos (`500 template_invalid`) al cambiar dígitos o TTL

**Ubicación:** `internal/otp/otp.go:266-284`; `internal/store/templates.go:23-41`;
`internal/service/service.go:241-252`; `internal/store/settings.go:131-158`;
`internal/store/apps.go:129-154`; `web/static/js/app.js:99,113-128`.

**Impacto:** `ValidateTemplate` valida con una muestra fija (`minutes=5` y los
dígitos actuales). Si se guarda una plantilla cerca del límite de 160
caracteres y luego se sube `otp_code_digits` (p. ej. 6→8), se aumenta el TTL
global a ≥600 s (`{minutes}` pasa de 1 a 2 dígitos) o se define un override de
TTL de app, el render real supera 160 caracteres y **todos** los envíos de esa
app/purpose devuelven `500 template_invalid` antes de crear solicitud/job (no
aparece en logs/métricas). El preview JS usa `000000` y `5` fijos y tampoco
avisa.

**Reproducción / evidencia:** sonda `TestProbeSettingsDigitsChangeBreaksExistingTemplate`
(`evidence/probes-output.txt`) y sondas web
`TestProbeTemplateBreaksAfterTTLChange`/`TestProbeTemplateDigitsBoundary`
(`evidence/goldfish-web-probes.log`):

```
PROBE after raising digits to 8: template_invalid: ... el SMS ocupa 161 caracteres y el máximo es 160
send after app TTL=600 (minutes 10): HTTP 500 ... ocupa 161 caracteres ...
```

**Dirección recomendada (no aplicada):** validar contra el peor caso de
dígitos/minutos efectivos, revalidar plantillas al cambiar ajustes/overrides y
usar los valores efectivos en el preview.

### AUD-08 — P2 — VERIFIED — Carrera de eventos del worker: `routeWaiter` puede enviar a un canal huérfano y perder `job_sent`/`job_failed`

**Ubicación:** `internal/pool/manager.go:163-176,206-212,509,528-560,542-560`.

**Impacto:** `routeWaiter` busca el waiter bajo `RLock`, suelta el lock y luego
hace el envío no bloqueante; el despacho puede expirar/desconectarse, llamar
`removeWaiter` y drenar el canal (vacío) antes de que `routeWaiter` empuje el
evento. El evento queda en un canal huérfano y `routeWaiter` devolvió `true`, así
que no se llama a `handleUnrouted`. Si era `job_sent` (o un prefijo de recibo),
el job queda `queued` pese a que el SMS salió; el cliente ve `202 pending`,
luego `failed/expired` al vencer el OTP y el costo no se registra. Además, si
el canal de 8 eventos está lleno, el `default` descarta el mensaje pero devuelve
`true`, omitiendo también `handleUnrouted`.

**Reproducción / evidencia:** sonda `TestProbeRouteWaiterOrphanInstrumented`
del revisor pool (hook de instrumentación solo en copia temporal; la ventana sin
instrumentar es estrecha: 0/200000 en un bucle) en
`evidence/goldfish-pool-probes.log`:

```
dispatch outcome while routeWaiter paused: {Status:pending FailureCode:}
after routeWaiter resumed: job.status=queued sent_at=<nil> cost_cup=<nil> otp.status=pending
```

**Dirección recomendada (no aplicada):** hacer atómica la entrega/eliminación
del waiter (o marcar el waiter cerrado bajo el mismo lock) y devolver `false`
para que `handleUnrouted` procese el evento si el canal está lleno/cerrado.

### AUD-09 — P2 — VERIFIED (repro servidor; traza Android) — `sweepStaleSending` convierte un `sending` ambiguo en `job_failed "interrupted"` y el servidor falla el OTP para siempre

**Ubicación:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:54,121-128,329-332,452-495`;
`.../data/JobStore.kt:126-145,147-157`; `.../net/Wire.kt:43-54`;
`internal/pool/manager.go:659-666`; `internal/store/otp_jobs.go:452-470`.

**Impacto:** el worker persiste `sending` antes de llamar a `SmsManager`. Si el
proceso muere o el broadcast SENT se retrasa >120 s (radio dormida, reinicio,
PIN de SIM, fallo OEM), `sweepStaleSending` marca el job local como
`failed/interrupted` y `Wire` emite solo `job_failed` (sin códigos SENT/DELIVERY).
El servidor (sin waiter tras 12 s) llama `handleUnrouted`→`MarkJobFailedDispatch`:
intento y job fallidos, OTP `failed`. Si el SMS sí salió, el usuario recibe un
código válido pero `POST /v1/otp/verify` devuelve `409 otp_unavailable`; un
`job_sent`/`job_delivered` posterior no puede recuperar el estado porque
`MarkAttemptSent` excluye `failed`, `MarkJobSent` exige `queued`,
`MarkJobDelivered` exige `sent` y Android `markSent` solo acepta
`committed`/`sending`. No se registra costo.

**Reproducción / evidencia:** sonda `TestProbeAmbiguousInterruptedFailsJob`
(`evidence/goldfish-pool-probes.log`):

```
after interrupted: job.status=failed stage=dispatch code=interrupted otp.status=failed
after late job_sent: job.status=failed sent_at=<nil> cost_cup=<nil> otp.status=failed
```

**Dirección recomendada (no aplicada):** tratar `interrupted`/fallos tras
`job_started` como ambiguos (no fallo definitivo del OTP) para permitir
reconciliación tardía o expiración controlada; distinguir fallos pre-send
definitivos de estados ambiguos en el protocolo.

### AUD-10 — P2 — VERIFIED — `job_failed` explícito después del commit dispara failover a otra SIM, contra la invariante de no reasignar tras el commit

**Ubicación:** `internal/pool/manager.go:499-522`; `README.md:51-55`;
`docs/design/opencuotp-v1.md:86-91`; `internal/pool/README.md`;
`android/.../SmsStatusReceiver.kt:23-31`; `.../Wire.kt:43-54`.

**Impacto:** el README afirma que solo se reasigna antes de que el commit haya
sido encolado y que después es ambiguo y no se reenvía; el diseño también dice
«After commit the server never reassigns automatically, to avoid duplicate
SMS». Sin embargo, si llega `job_failed` durante la fase de resultado (tras
`hub.Send(commit)==true`), el código marca el intento fallido, excluye la SIM y
continúa el bucle, ofreciendo el mismo OTP/SMS a otra SIM. Hoy el worker emite
`job_failed` post-commit para fallos de pre-envío/SENT error, pero si el fallo
es ambiguo o cambian los tiempos (`resultTimeout`/`STALE_SENDING_MS`), se puede
enviar un segundo SMS con doble costo. La documentación además es contradictoria
entre diseño/README/pool README.

**Reproducción / evidencia:** sonda `TestProbePostCommitJobFailedFailsOver`
(`evidence/probes-output.txt`): con dos SIM, intento 1 acepta, recibe commit y
envía `job_failed sent_result_1`; la SIM 2 recibe `job_offer`, se envía y el
resultado final es `OutcomeSent` con 2 intentos.

**Dirección recomendada (no aplicada):** decidir y alinear contrato y código:
reasignar solo ante fallo explícitamente pre-envío garantizado, y tratar
`job_failed` post-commit como ambiguo (o documentar el riesgo y eliminar la
dependencia de tiempos); actualizar README/diseño/README del pool.

### AUD-11 — P2 — VERIFIED — POST de crear/rotar secretos sin PRG: recargar re-ejecuta y rota la API key mostrada o duplica apps/teléfonos

**Ubicación:** `web/handlers_apps.go:83-91,163-179`;
`web/handlers_devices.go:144-159,224-246`.

**Impacto:** crear app, rotar key, crear teléfono y generar código de
emparejamiento responden `200` con la página de detalle directamente desde el
POST (sin redirección POST-Redirect-GET). Recargar/reenviar el formulario:
- en `POST /apps/{id}/rotate-key` rota **otra vez** e invalida inmediatamente la
  key que el admin acaba de copiar (un backend con esa key recibe 401);
- en `POST /apps` crea una segunda app con el mismo nombre y nueva key;
- en `POST /devices` crea un dispositivo duplicado y nuevo código;
- en `POST /devices/{id}/pairing-code` invalida el QR/código que se estaba
  escaneando.
El aviso dice «solo se muestra una vez», pero el flujo real permite reenvíos
accidentales.

**Reproducción / evidencia:** informe/probe web (`evidence/reviews/goldfish-web.md`,
`evidence/goldfish-web-probes.log`) `TestProbeNonPRGRotateAndCreate`:

```
after repeating POST (refresh): apps=2 keyChanged=true
post rotate-key key1 prefix=ocp_live_J ... repeating rotate-key: keyChanged=true
using previously shown key k1 after refresh: HTTP 401 invalid_api_key
```

**Dirección recomendada (no aplicada):** usar PRG con flash de un solo uso (o
página de confirmación no reenviable) para mostrar la key/código una sola vez;
hacer idempotentes las creaciones/rotaciones o exigir confirmación explícita.

### AUD-12 — P2 — VERIFIED — Sesión vencida durante el polling HTMX inyecta la página de login completa dentro del panel en vivo

**Ubicación:** `web/server.go:327-343,104,119,122`;
`web/templates/overview.html:22`; `web/templates/devices.html:13`;
`web/templates/device_detail.html:6`; `web/templates/login.html:1-58`.

**Impacto:** cuando la sesión de 7 días vence (o se cierra en otra pestaña)
mientras Resumen/Teléfonos/detalle están abiertos, el poll HTMX cada 5 s pide
un parcial; `requireAdmin` responde `303 /login`; htmx sigue la redirección,
recibe la página completa de login (200) y la inserta con `innerHTML` dentro de
`#overview-live`/`#devices-live`/`#device-live`. El dashboard queda híbrido y
roto, con el polling activo, sin redirección limpia a `/login`.

**Reproducción / evidencia:** `TestProbeSessionExpiredPartial`
(`evidence/goldfish-web-probes.log`): `GET /partials/overview` sin sesión →
`303 Location="/login"`; siguiendo la redirección → `200` con HTML de
`Entrar · OpenCuOTP`.

**Dirección recomendada (no aplicada):** para peticiones HTMX/parciales
devolver `HX-Redirect: /login` (o `401` con `HX-Redirect`) en lugar de un 303
HTML, para que htmx haga redirección de página completa.

### AUD-17 — P2 — VERIFIED (lógica; impacto condicional a desfase del reloj) — `recoverCommittedJobs` de Android usa el reloj del teléfono (`serverOffsetMs=0`) antes de recibir `welcome`

**Ubicación:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:89-91,110-131,274,346-358,409-414,483-495`;
`docs/egm/review-goldfish.md:29` (afirmación de que recovery usa `serverNowMs()`).

**Impacto:** `recoverCommittedJobs()` se lanza en `onCreate` antes de abrir el
socket y antes de cualquier `welcome`/`config`/`heartbeat_ack` que actualice
`serverOffsetMs`; por tanto `serverNowMs()` es el reloj local del teléfono.
Con reloj adelantado, un job `committed` aún vigente se marca `failed("expired")`
y nunca se envía; al conectar se reporta `job_failed(expired)` y el servidor
falla el OTP antes de tiempo. Con reloj atrasado se puede enviar un OTP ya
vencido en servidor (carrera con AUD-03, con costo real). La rama de expirado
tampoco llama a `pushJobState` de inmediato, por lo que el reporte puede esperar
a un replay/reconexión posterior. La corrección previa de usar `server_time` no
cubre esta ruta. Verificado por lógica/traza de código, no en dispositivo.

**Reproducción / evidencia:** `evidence/reviews/goldfish-android.md` (F2) y
`evidence/reviews/goldfish-pool.md` (EGM-POOL-09).

**Dirección recomendada (no aplicada):** diferir las decisiones de expiración
de recuperación hasta tener `serverOffsetMs` (tras `welcome`/`config` o
persistiendo última hora de servidor) y emitir el estado consistente al marcar
expirado.

---

## Hallazgos P3

### AUD-13 — P3 — VERIFIED — DST de La Habana: `DayBounds` desplaza/omite una hora, las métricas etiquetan mal el día y el tope de 92 días admite 93

**Ubicación:** `internal/store/settings.go:183-191`;
`web/handlers_metrics.go:64-72,104-113`.

**Impacto:** el 2026-03-08 (inicio de DST en `America/Havana`, medianoche
inexistente) Go normaliza `2026-03-08 00:00` a `2026-03-07 23:00-05:00` y
`AddDate` produce cubetas de 23 h desplazadas: el día 7 termina a las 23:00, el
día 8 empieza el día 7 a las 23:00 y la hora local 23:00–24:00 del día 8 no
pertenece a ninguna cubeta. Afecta cuotas/presupuestos globales y de app,
límite diario de SIM, cuota de destinatario y métricas; `GET
/metrics?from=2026-03-08&to=2026-03-08` muestra `07 mar → 07 mar`. El tope de
92 días usa `int(toDay.Sub(fromDay).Hours()/24)+1`, que con DST acepta un rango
de 93 días calendario sin aviso. El fallback (2026-11-01, 25 h) sí es correcto.

**Reproducción / evidencia:** sondas `TestProbeDayBoundsDST`,
`TestProbeMetricsRangeDSTOffByOne` (`evidence/probes-output.txt`) y
`TestProbeMetricsSingleDayDSTLabel` (`evidence/probe-dst-metrics.txt`):

```
DayBounds 2026-03-07: start=2026-03-07T00:00:00-05:00 end=2026-03-07T23:00:00-05:00 hours=23.0
DayBounds 2026-03-08: start=2026-03-07T23:00:00-05:00 end=2026-03-08T23:00:00-04:00 hours=23.0
metrics single day 2026-03-08 RangeLabel="07 mar → 07 mar"
metrics 2026-03-01..2026-06-01 (93 calendar days): adjusted from=2026-03-01 warn=""
```

**Dirección recomendada (no aplicada):** calcular `start`/`end` explícitamente
para fechas locales (manejando medianoche inexistente) y reutilizar el mismo
helper en métricas; calcular el tope de días por fecha calendario, no por
duración/24.

### AUD-14 — P3 — VERIFIED — Un OTP vencido sin enviar termina como `expired` o `failed` según el orden de Verify/`ExpireStale`; Verify devuelve 410 o 409

**Ubicación:** `internal/service/service.go:398-411,474-478`;
`internal/store/otp_jobs.go:508-522`.

**Impacto:** para una solicitud `pending`+job `queued` que vence sin enviarse:
- si `Verify` corre primero, el OTP se persiste `expired` y `Verify` devuelve
  `410 otp_expired` (luego `ExpireStale` falla el job pero deja `expired`);
- si `ExpireStale` corre primero, el OTP queda `failed` y `Verify` devuelve
  `409 otp_unavailable`;
- `GetRequestStatus` antes del ticker reporta `expired`+`queued`, luego
  `send_status:"failed"` con OTP `expired` o `failed`.
El estado público es no determinista para el mismo resultado lógico.

**Reproducción / evidencia:** sonda `TestProbeExpiredQueuedStatusDivergence`
(`evidence/goldfish-pool-probes.log`):

```
branch A (Verify first): ... verify1 status=410 code=otp_expired | ... status=expired send=failed verify2 status=410
branch B (ExpireStale first): ... status=failed send=failed verify status=409 code=otp_unavailable
```

**Dirección recomendada (no aplicada):** definir un único estado terminal para
«expirado antes de enviar» y hacer que `Verify`, `GetRequestStatus` y
`ExpireStale` coincidan sin depender del orden.

### AUD-15 — P3 — VERIFIED — Un replay idempotente se rompe si cambia `allowed_prefixes`

**Ubicación:** `internal/service/service.go:125-149,326-364`; contraste con
`README.md:114-115`.

**Impacto:** la validación mutable de prefijos occurre antes de
`replayIfExists`. Si un admin cambia `allowed_prefixes` y ya no incluye el
prefijo de una solicitud aceptada, repetir la misma `Idempotency-Key` con el
mismo payload devuelve `400 disallowed_prefix` en vez de la misma
solicitud/resultado, rompiendo la promesa de idempotencia.

**Reproducción / evidencia:** sonda `TestProbeReplayBrokenByPrefixChange`
(`evidence/goldfish-pool-probes.log`): `replay after allowed_prefixes change:
status=400 code=disallowed_prefix`.

**Dirección recomendada (no aplicada):** hacer el lookup/replay de
idempotencia tras normalización sintáctica y antes de políticas mutables como
prefijos, o documentar explícitamente que esos cambios invalidan replays.

### AUD-16 — P3 — VERIFIED (ausencia en servidor) / SUSPECTED (pérdida de commit en Android) — Sin recuperación de jobs `queued` huérfanos tras reinicio del servidor o commit perdido

**Ubicación:** `internal/pool/manager.go:77-95,358-538`;
`internal/service/service.go:281-314`; `internal/store/queries.go:303-323`;
`android/.../WorkerService.kt:346-358,483-495,503-520`;
`android/.../data/JobStore.kt:205-217`; `android/.../net/Wire.kt:31-57`.

**Impacto:** el servidor no tiene ninguna recuperación al arrancar para jobs
`queued` cuyo goroutine de despacho murió con el proceso: `Run` solo cierra
sockets viejos y ejecuta `ExpireStale` (que espera a `expires_at`). Esos jobs
siguen `queued` hasta el TTL (por defecto 300 s, máximo 3600 s) y `UsageInRange`
los sigue contando como reserva de cuota/presupuesto de app/global. En Android,
si el `job_commit` se pierde tras encolarse (`Hub.Send` true) o el proceso muere
con estado local `accepted`/`committed`, `replayRecent`/`jobEvents` no emiten
nada para estados no terminales y `recoverCommittedJobs` solo corre en
`onCreate`; el cliente queda `202 pending` hasta que expire el OTP sin que se
envíe SMS. La pérdida de frame en dispositivo no se reprodujo físicamente
(traza de código); la ausencia de recuperación en servidor es verificable por
código (`static-checks.txt`).

**Reproducción / evidencia:** `evidence/reviews/goldfish-pool.md`
(EGM-POOL-08), `evidence/reviews/goldfish-core.md` (recuperación no existe en
`Manager.Run`), `evidence/static-checks.txt` (únicas llamadas a `Dispatch` son
desde `Service.Send`).

**Dirección recomendada (no aplicada):** al arrancar, reconciliar/redespachar
jobs `queued` sin intento o fallarlos de forma segura; en Android reanunciar o
reintentar `accepted`/`committed` al reconectar sin violar at-most-once.

### AUD-18 — P3 — VERIFIED — `{minutes}` redondea el TTL hacia arriba (30 s → «1 min», 90 s → «2 min»)

**Ubicación:** `internal/service/service.go:248`; `internal/otp/otp.go:253-263`.

**Impacto:** `minutes := (ttl + 59) / 60` sobreestima el vencimiento visible en
el SMS para TTL no múltiplos de 60 (rango permitido 30–3600 s): 30 s dice
1 min, 90 s dice 2 min. El texto del SMS no coincide con `expires_at`.

**Reproducción / evidencia:** sonda `TestProbeTTLMinutesRounding` del revisor
core (`evidence/reviews/goldfish-core.md`): TTL 90 s → «Vence en 2 min.»;
TTL 30 s → «Vence en 1 min.».

**Dirección recomendada (no aplicada):** definir redondeo/format exacto
(p. ej. segundos para <60 s, o restringir TTL a múltiplos de 60 s) y probarlo.

### AUD-19 — P3 — VERIFIED — Zona horaria vacía se acepta y guarda como UTC

**Ubicación:** `internal/store/settings.go:37-43,63-65`;
`web/handlers_settings.go:56`.

**Impacto:** `time.LoadLocation("")` devuelve `UTC, nil`; si se envía el campo
vacío/espacios (el input HTML es `required`, pero un POST directo o una
modificación futura puede hacerlo), se guarda `timezone=""` y `Location()` pasa
a UTC, desplazando 4–5 h las ventanas diarias de cuotas/presupuestos/límites de
SIM/métricas respecto a `America/Havana`. No muestra error de zona inválida.

**Reproducción / evidencia:** sonda `TestProbeEmptyTimezoneAccepted` del
revisor core (`evidence/reviews/goldfish-core.md`):
`UpdateSettings(Timezone="") => err=<nil> saved="" loc=UTC`.

**Dirección recomendada (no aplicada):** rechazar zona vacía o aplicar
explícitamente el valor por defecto documentado; añadir prueba.

### AUD-20 — P3 — VERIFIED (ausencia) — Sin retención/purga de `otp_requests`, `sms_jobs` ni `sms_attempts`; sin UI para borrar datos de prueba

**Ubicación:** `internal/store/migrations/0001_init.sql:109-178`;
`internal/store/otp_jobs.go:499-525`; `internal/pool/manager.go:77-95`;
`evidence/static-checks.txt`.

**Impacto:** `ExpireStale` solo cambia estados; no existe ningún `DELETE` para
solicitudes/jobs/intentos (solo sesiones, apps y plantillas). Los datos crecen
indefinidamente y conservan teléfono, referencia, costos y códigos crudos sin
política de retención documentada. El brief de producción ya señala que no hay
UI para borrar los dos registros de prueba fallidos (`v101-locked`). Para volumen
personal el crecimiento es lento, pero no hay límite ni operación de limpieza.

**Dirección recomendada (no aplicada):** definir y documentar una política de
retención con purga periódica/anonymización (o herramienta admin con backup y
confirmación) y conservar agregados de gasto si se necesitan históricos.

### AUD-21 — P3 — VERIFIED (comportamiento; decisión de producto) — La tasa de verificación incluye solicitudes fallidas de despacho y el embudo omite esos fallos

**Ubicación:** `internal/store/queries.go:30-36,45-81`;
`web/templates/overview.html:59-62,137-139`;
`web/templates/metrics.html:39-41,68-90`; `web/handlers_metrics.go:212-226`.

**Impacto:** `Metrics.Requests` incluye todas las solicitudes creadas en el
rango, también las que fallaron en despacho (`503 no_device`) y nunca enviaron
SMS. En el estado documentado de producción (5 solicitudes, 3 verificadas, 2
fallos `no_device`), Resumen/Métricas muestran «3 verificadas · tasa 60 %»
aunque los 3 SMS enviados se verificaron (100 %). El embudo muestra
Solicitudes 5 → Enviados 3 → Verificados 3 sin fila de «fallidos al envío», así
que parece una caída de verificación de usuarios. El CSV sí incluye
`fallidos_envio`.

**Reproducción / evidencia:** sonda `TestProbeVerifyRateIncludesFailedDispatch`
(`evidence/probes-output.txt`): `requests=2 verified=1 sent=1 dispatch_failed=1
verify_rate=0.500`; sonda web `TestProbeMetricsUnknownAppAndRate` con 5/3/2 →
`verify rate=60.0%` (`evidence/goldfish-web-probes.log`).

**Dirección recomendada (no aplicada):** decisión de producto: o excluir
fallidos de despacho del denominador de tasa de verificación, o documentar la
definición y mostrar «verificados/enviados» y una fila de fallidos de despacho
en el embudo; fijar la semántica con un test.

### AUD-22 — P3 — VERIFIED — El Resumen reporta SIM «listas»/activas aunque el teléfono esté pausado/offline o la SIM ausente

**Ubicación:** `web/handlers_overview.go:61-72`;
`web/templates/overview.html:6-7,133-134,150-167`.

**Impacto:** `activeSims` cuenta cualquier SIM con número y `IsActive`, sin
mirar `IsPresent`, estado del dispositivo (paused/revoked) ni si está online.
El Resumen muestra «SIM listas» con punto verde y marca el paso 3 del onboarding
como completado aunque no se pueda enviar por esa SIM; la selección real del
pool exige dispositivo activo+online, SIM activa+presente+número+cupo+intervalo.

**Reproducción / evidencia:** `TestProbeOverviewActiveSims`
(`evidence/goldfish-web-probes.log`): dispositivo `paused`, SIM `present=false`,
`active=true` con número → `SIM listas` = 1 y hero muestra `SIM activas`.

**Dirección recomendada (no aplicada):** distinguir «configurada/activa» de
«lista para enviar» (dispositivo activo+online, SIM presente, número, cupo).

### AUD-23 — P3 — VERIFIED — Filtros de logs con fechas invertidas intercambian los datos pero dejan los campos/URL invertidos; avisos se muestran como error

**Ubicación:** `web/handlers_logs.go:58-82`; contraste `web/handlers_metrics.go:56-63`;
`web/templates/layout.html:113-116`.

**Impacto:** con `?from=2026-12-31&to=2026-12-01`, la consulta usa el rango
intercambiado (dic 1–31) pero los inputs siguen mostrando Desde=2026-12-31 /
Hasta=2026-12-01 y los enlaces de paginación conservan los valores invertidos
(se re-intercambian en cada request); el admin no ve qué rango se consultó.
Además, avisos no fatales (fechas intercambiadas, ajuste de 92 días en métricas)
se renderizan bajo el título de error «No se pudo completar» aunque la página
cargó datos.

**Reproducción / evidencia:** sonda `TestProbeLogFiltersInvertedDatesNotReflected`
(`evidence/probes-output.txt`): `f.From=2026-12-31 f.To=2026-12-01`, mientras
`FromMs=2026-12-01` y `ToMs=2026-12-31`; informe web
`TestProbeLogsInvertedDates`.

**Dirección recomendada (no aplicada):** actualizar `f.From`/`f.To` tras
intercambiar (como métricas) y renderizar avisos en un alerta no-error.

### AUD-24 — P3 — VERIFIED — Página fuera de rango en logs muestra estado vacío engañoso y oculta la paginación

**Ubicación:** `web/handlers_logs.go:136-148`; `web/templates/logs.html:51,54,97-101`.

**Impacto:** con 30 filas (2 páginas), `/logs?page=99` muestra «30 solicitudes ·
página 99 de 2», el vacío «No hay registros con estos filtros / Prueba ampliar
el rango» (falso: sí hay registros) y no renderiza los controles de paginación
porque están dentro de `{{if .Logs}}`; el usuario debe editar la URL o perder
filtros con «Limpiar».

**Reproducción / evidencia:** `TestProbeLogsOutOfRangePage`
(`evidence/goldfish-web-probes.log`): contiene `página 99 de 2`,
`No hay registros con estos filtros`, `30 solicitudes`.

**Dirección recomendada (no aplicada):** clampear `Page` a `Pages` o mostrar un
estado «página fuera de rango» con enlaces a la primera/última página.

### AUD-25 — P3 — VERIFIED — Filtro `app` inexistente devuelve datos vacíos mientras la UI dice «Todas»

**Ubicación:** `web/handlers_logs.go:41-45`;
`web/handlers_metrics.go:30-34,183-190`; `web/templates/logs.html:8-11`;
`web/templates/metrics.html:8-11,32`.

**Impacto:** cualquier entero positivo se acepta como `app` sin verificar que
exista. `/logs?app=9999` filtra por 9999 y muestra «0 solicitudes» mientras el
select cae en la opción «Todas»; `/metrics?app=9999` muestra KPIs en 0, «Por
app» vacío y subtítulo «Todas las apps» (y el CSV exporta ceros). Un enlace
viejo/typo parece «sin datos para todas las apps» en lugar de «app desconocida».

**Reproducción / evidencia:** `TestProbeLogsUnknownAppAndPlain404` y
`TestProbeMetricsUnknownAppAndRate` (`evidence/goldfish-web-probes.log`).

**Dirección recomendada (no aplicada):** validar que la app exista; si no,
ignorar el filtro con aviso explícito o mostrar un estado de app desconocida
consistente en logs/métricas/CSV.

### AUD-26 — P3 — VERIFIED — El toast de conflicto al borrar una app filtra el prefijo interno `conflict:`

**Ubicación:** `internal/store/apps.go:177-179`; `web/handlers_apps.go:192-195`;
`web/templates/layout.html:103-108`.

**Impacto:** borrar una app con historial redirige con
`err=conflict%3A+la+app+tiene...` y el toast muestra
`conflict: la app tiene historial de OTP...` — un prefijo interno en inglés en
la UI española (otros handlers traducen `ErrConflict`).

**Reproducción / evidencia:** `TestProbeAppDeleteConflictMessage`
(`evidence/goldfish-web-probes.log`): `toast contains 'conflict:': true`.

**Dirección recomendada (no aplicada):** mapear `errors.Is(err,
store.ErrConflict)` a un mensaje limpio en `handleAppDelete`.

### AUD-27 — P3 — VERIFIED — El refresco HTMX deja obsoletos el reloj/estado del topbar-sidebar y las tarjetas de configuración de SIM; `#live-dot` no existe

**Ubicación:** `web/templates/layout.html:56-70`; `web/templates/overview.html:22`;
`web/templates/devices.html:13`; `web/templates/device_detail.html:6-8,19-84`.

**Impacto:** solo se refresca `#overview-live`/`#devices-live`/`#device-live`;
el reloj, el pill «En vivo» y el contador lateral del sidebar quedan congelados
hasta recargar. En el detalle de teléfono, la sección «Líneas del teléfono»
(cards de SIM, chips Detectada/Activa, uso, panel de emparejamiento) está fuera
del parcial: si el worker conecta o reporta SIM después de abrir la página, el
panel superior se actualiza pero las cards siguen diciendo «Sin SIM reportadas
todavía» hasta recargar. `hx-indicator="#live-dot"` apunta a un elemento
inexistente (atributo muerto).

**Dirección recomendada (no aplicada):** incluir el chrome/estado en los
parciales (u out-of-band swaps), mover la lista/config de SIM a un parcial
refrescable y eliminar o implementar `#live-dot`.

### AUD-28 — P3 — VERIFIED — IDs inválidos en páginas admin devuelven el 404 de texto plano de Go en vez de la página 404 estilizada

**Ubicación:** `web/server.go:165-178`; `web/handlers_apps.go`;
`web/handlers_devices.go`; `web/handlers_logs.go:172-174`.

**Impacto:** `GET /logs/otp_does_not_exist`, `/devices/9999`, apps/plantillas
inexistentes, etc. devuelven `404 page not found` sin layout, nav ni enlace de
volver, mientras que una ruta inexistente sí usa `page_not_found` estilizada.

**Reproducción / evidencia:** `TestProbeLogsUnknownAppAndPlain404`
(`evidence/goldfish-web-probes.log`): `GET /logs/otp_does_not_exist` →
`404 page not found`; `/no-such-page` → HTML estilizado.

**Dirección recomendada (no aplicada):** centralizar los 404 admin en el mismo
renderizador `page_not_found`.

---

## Worker Android (revisión Goldfish independiente)

El revisor Android (`evidence/reviews/goldfish-android.md`) cubrió todo el
código Kotlin, manifest, recursos y compatibilidad con el protocolo del
servidor. Además de **AUD-29 (P1)** y **AUD-17 (P2)** documentados arriba,
encontró los siguientes P3 verificados con simulación JVM/SQLite:

### AUD-30 — P3 — VERIFIED — `DELIVERED`/`DELIVERY_FAILED` antes de `SENT` descarta el código crudo SENT y lo reenvía como `result_code: 0`

**Ubicación:** `android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt:136-183`;
`android/app/src/main/java/com/opencuotp/worker/net/Wire.kt:43-67`;
contrato en `android/README.md:39-41` y `README.md:161-162`.

**Impacto:** `markDelivered` acepta `sending`→`delivered` y `markDeliveryFailed`
acepta `sending`→`failed`; cuando luego llega el broadcast SENT,
`markSent`/`markFailed` solo aceptan `committed`/`sending` y devuelven `false`.
El código crudo real del operador (p. ej. `-1`) se pierde y `Wire.jobEvents`
emite `job_sent` con `result_code = sentCode ?: 0`, guardando `0` en
`sms_attempts.sent_result_code` en lugar del crudo real; el contrato dice
«guarda el código crudo». En el orden contradictorio `DELIVERED(-1)` antes de
un `SENT` fallido, el fallo de envío se ignora y el job queda reportado como
enviado+entregado. El servidor acepta `0` como OK, así que no se pierde ni
duplica SMS; es fidelidad de evidencia/estado y el orden ya se observó en campo
en el Redmi 8 (`otp_23ae...`).

**Reproducción / evidencia:** simulación `sim_jobstore.py` con los predicados
SQL exactos (`evidence/goldfish-android-jobstore-sim.log`):

```
== DELIVERED(-1) before SENT(-1) ==
  markDelivered(-1)=True, markSent(-1)=False
  final row: {state: delivered, sent_code: None, delivery_code: -1}
  Wire: job_started; job_sent(result_code=0); job_delivered(receipt_code=-1)
== DELIVERY_FAILED(64) before SENT(-1) ==
  markDeliveryFailed(64)=True, markSent(-1)=False
  Wire: job_started; job_sent(result_code=0); job_delivery_failed(receipt_code=64)
```

**Dirección recomendada (no aplicada):** permitir registrar `sent_code` aunque
el estado ya sea `delivered` (y conservar fallos SENT si corresponde), o
persistir los resultados crudos SENT/DELIVERED de forma independiente del
estado.

### AUD-31 — P3 — VERIFIED — El estado «Token rechazado» no persiste; tras morir el proceso la UI dice «detenido manualmente» y «Iniciar servicio» entra en bucle 401/403

**Ubicación:** `WorkerService.kt:366-383`; `service/WorkerLog.kt:14-15`;
`ui/MainActivity.kt:477-485,517-522`; `data/Prefs.kt:82-84`;
`service/BootReceiver.kt:8-19`; `sms/SmsStatusReceiver.kt:54`.

**Impacto:** `handleAuthRejected` solo persiste `workerEnabled=false` y pone
`WorkerLog.status="Token rechazado"` en memoria de proceso; tras matar el
proceso (MIUI/HyperOS, swipe, reinicio), `MainActivity` muestra «Servicio
detenido manualmente», no avisa re-emparejar y el botón «Iniciar servicio»
vuelve a iniciar el servicio que recibe 401/403 otra vez. `BootReceiver` no
arranca mientras `workerEnabled=false`, así que el teléfono queda offline tras
reiniciar sin pista de que hay que desvincular/re-emparejar. No hay pérdida de
datos.

**Dirección recomendada (no aplicada):** persistir el motivo de rechazo en
`Prefs` (limpiarlo al desvincular/emparejar correctamente) y derivar de ahí el
estado/aviso de la UI y el bloqueo de `ensureRunning`.

### AUD-32 — P3 — VERIFIED — El replay de Android (`ORDER BY updated_at ASC LIMIT 500`) omite los terminales más recientes si hay >500 en 24 h; la poda solo corre al arrancar/reconectar

**Ubicación:** `android/.../data/JobStore.kt:205-229`;
`android/.../service/WorkerService.kt:55,503-520`;
`internal/store/devices.go:456` (daily_limit hasta 100000); `web/handlers_devices.go:301-345`.

**Impacto:** con más de 500 jobs terminales actualizados en las últimas 24 h
(posible al subir `daily_limit`; los límites por defecto 30/SIM lo mantienen
latente), `listReplayable` devuelve los 500 **más viejos** y omite los más
recientes, justo los que probablemente contienen el SENT/DELIVERED no
reportado tras una desconexión. Si el socket queda conectado, esos eventos
pueden no reenviarse antes de que expire la ventana de 24 h; el servidor ve el
job `queued`→`failed(expired)`. Además, `prune()` solo corre en `onCreate` y al
final de `replayRecent()` (inicio/reconexión), no con el socket estable.

**Reproducción / evidencia:** `sim_jobstore.py` (`evidence/goldfish-android-jobstore-sim.log`):
501 filas terminales → `replayed count: 500`, `newest row included? False`,
`oldest row included? True`, omitida `att500`.

**Dirección recomendada (no aplicada):** priorizar los más recientes/no
sincronizados (o paginar toda la ventana hasta alcanzar), y podar
periódicamente aunque no haya reconexión.

### AUD-33 — P3 — VERIFIED — La notificación persistente vuelve a «Conectando con el servidor…» en cada `onStartCommand` estando ya conectado

**Ubicación:** `android/.../service/WorkerService.kt:133-143,216-223,346-358`;
llamadores `ui/MainActivity.kt:164`, `sms/SmsStatusReceiver.kt:54`.

**Impacto:** `onStartCommand` siempre llama `startForegroundCompat("Conectando
con el servidor…")`; al abrir la app (`onResume`→`ensureRunning`) o tras cada
recibo SENT/DELIVERED que llama `ensureRunning`, se re-emite la notificación
con texto «Conectando…» y `ensureConnection()` retorna temprano porque ya está
conectado, sin restaurar «Conectado y escuchando». Es cosmético/observabilidad:
el estado en la app sigue correcto, pero la notificación queda engañosa hasta
la siguiente reconexión real.

**Dirección recomendada (no aplicada):** elegir el texto según el estado actual
(`connected` → conectado) o refrescar la notificación tras `ensureConnection()`
si ya estaba conectado.

### Cobertura Android verificada como limpia

- Nombres/campos/unidades del protocolo worker↔servidor coinciden
  (`hello`/`heartbeat`/`welcome`/`config`/`heartbeat_ack`/`job_offer`/`job_commit`
  y eventos `job_accept`/`reject`/`started`/`sent`/`failed`/`delivered`/
  `delivery_failed`), incluido el replay `started→sent→delivery` aceptado por
  los handlers idempotentes del servidor.
- Invariante de envío único por `attempt_id`: `JobStore.markSending` es un
  `UPDATE` condicional `committed→sending`; `recoverCommittedJobs` solo retoma
  `committed`; `job_commit` repetido no reenvía.
- Detección 401/403 en `onFailure` verificada con OkHttp 4.12.0
  (`WsRejectTest`).
- Migración CE→DP de `Prefs`, manifests `directBootAware`, FGS
  `specialUse`, boot receiver y permisos revisados sin defectos.
- Reglas de emparejamiento/QR/URL, `SmsSender`/`PendingIntent`/clasificación
  `-1`/`0`, y compatibilidad v1.0.1↔v1.0.2 revisadas sin defectos (salvo los
  hallazgos listados).

## Limitaciones y notas de entorno

- **Sin dispositivo Android/emulador:** las conclusiones Android son revisión
  estática/traza de código y simulación en copia temporal; no se instaló APK ni
  se tocaron teléfonos. Los hallazgos Android que dependen de hardware se
  marcan SUSPECTED si no hubo reproducción directa.
- **Sin mutaciones de producción:** solo `GET /healthz`; las métricas reales
  citadas (5 solicitudes/3 verificadas, etc.) provienen de
  `docs/egm/audit-brief.md`, no de una consulta autenticada al panel.
- **Copia temporal de sondas:** `C:\Users\Rolando\AppData\Local\Temp\opencode\audit-main`;
  las sondas de revisores viven en `...\goldfish-core`, `...\goldfish-pool`,
  `...\goldfish-web`, `...\goldfish-android`.
- **Condiciones del entorno:** el primer `go test` mostró el aviso conocido de
  Windows/Defender (`unlinkat ... being used by another process`) después de
  todos los `ok`; la ejecución limpia posterior quedó en exit 0
  (`evidence/go-test-baseline.txt`). El brief ya documenta ese artefacto.
- **Drift documental:** ver `2026-12-31_DRIFT_REPORT.md`.
- **EGM anotado:** ver `goldfish_review_report.md` y `ub-mode-log.md`.
