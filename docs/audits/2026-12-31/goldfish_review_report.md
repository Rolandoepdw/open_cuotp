# Goldfish Annotated Review Report

**Target:** `C:/Rolando/AProjects/open_cuotp` — commit `a38a039` (auditoría de lógica
de negocio, funcionamiento y casos extremos; temas de seguridad excluidos).
**Fecha:** 2026-12-31.
**Status:** open — auditoría de solo lectura; **ningún hallazgo fue corregido ni
se aplicó ningún edit** al código de la aplicación.

**Revisores Goldfish (contexto fresco):** `goldfish-core` (OTP/servicio/store),
`goldfish-pool` (pool/protocolo/API), `goldfish-web` (dashboard/UI),
`goldfish-android` (worker Kotlin). Consolidación y verificación: Elefante
(`ub-mode`). Informes completos y evidencia en `audit-report.md`, `evidence/`.

**Leyenda:** P0 = Bloqueante, P1 = Grave, P2 = Moderado, P3 = Menor. El detalle
completo, reproducción y evidencia de cada issue está en `audit-report.md`
(sección `AUD-xx`). `PROPOSE FIX` = defecto válido; `ESCALATE` = decisión de
producto/contrato que requiere al dueño.

## Prioritized Findings & AI Suggestions

### [Issue 1] [`goldfish-core` / `goldfish-pool`] - Severity: Major (P1 grave)
* **Affected Scope:** `AUD-01` — `web/templates/settings.html:91,96,101`, `apps.html:201`, `device_detail.html:59,63`, `web/format.go:73,119,130,144`, `internal/store/settings.go:100-103,131-137`.
* **Discrepancy Description:** Los inputs de dinero se renderizan con `%.2f` aunque el modelo guarda 4 decimales; guardar cualquier formulario reescribe los campos redondeados (5.5556 → 5.56).
* **Rationale:** El presupuesto/costo por SMS cambia silenciosamente (11.11 → 11.12 CUP) al tocar un ajuste no relacionado; afecta overrides de SIM y presupuestos.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Verificado con sonda `TestProbeSettingsFormTruncatesMoneyPrecision` (`evidence/probes-output.txt`).
* ***Proposed Edit:*** No aplicado (solo auditoría). Dirección: conservar precisión de 4 decimales en inputs editables y usar 2 solo en visualización.

### [Issue 2] [`goldfish-android`] - Severity: Major (P1 grave)
* **Affected Scope:** `AUD-29` — `android/.../service/WorkerService.kt:100-108,245-261,276-320,569-607`.
* **Discrepancy Description:** El cliente OkHttp no tiene timeout de handshake (`readTimeout=0`, sin `callTimeout`/watchdog); un stall TCP/TLS deja `connecting=true` para siempre y `ensureConnection`/`onAvailable`/`onStartCommand` no recuperan.
* **Rationale:** El worker queda offline hasta intervención manual; reproduce la desconexión que no reconectaba reportada en el brief.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Reproducido con OkHttp 4.12.0 JVM (`WsHandshakeHangTest`/`WssHandshakeHangTest`): sin `onOpen`/`onFailure` a los 26 s.
* ***Proposed Edit:*** No aplicado. Dirección: watchdog/timeout de fase de handshake que resetee `connecting` y reintente, sin cortar el WebSocket establecido.

### [Issue 3] [`goldfish-pool` / `elephant`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-02` — `internal/pool/manager.go:253-340,524-536`, `internal/store/devices.go:528-549`.
* **Discrepancy Description:** Un resultado ambiguo post-commit libera la reserva de SIM/device mientras el job sigue `queued`; el siguiente envío puede reutilizar la SIM y superar `daily_limit` y `max_inflight`.
* **Rationale:** Verificado con `daily_limit=1` y dos jobs enviados por la misma SIM (`evidence/probes-output.txt`); rompe protección de saldo/línea.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Sonda `TestProbeAmbiguousJobReleasesSimReservationAndBreaksDailyLimit` y `goldfish-pool` EGM-POOL-04.
* ***Proposed Edit:*** No aplicado. Dirección: contar/reservar cuota de SIM para jobs `queued` con intento asignado y mantener `inflight` hasta resolver el ambiguo.

### [Issue 4] [`goldfish-core` / `goldfish-pool`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-03` — `internal/store/otp_jobs.go:407-416,426-448,474-495,499-525`, `internal/pool/manager.go:510-516,580-614,674-720`.
* **Discrepancy Description:** `ExpireStale` falla jobs `queued` con intento `committed`/`started` (o verificados); SENT/DELIVERED tardíos se descartan; la API puede responder 200 `sent` con job/OTP `failed` y sin costo.
* **Rationale:** Verificado con sondas store y pool; pérdida de costos/métricas y `409 otp_unavailable` para un SMS posiblemente entregado.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeExpireStaleWhileCommittedOrStarted` (`evidence/probes-output.txt`), `TestProbeExpireStaleVsLateSent` (`evidence/goldfish-pool-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: no expirar intentos `committed`/`started`/verificados; permitir reconciliación tardía de SENT/DELIVERED con costo.

### [Issue 5] [`goldfish-core` / `goldfish-pool`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-04` — `internal/store/otp_jobs.go:529-544,452-471`, `internal/service/service.go:170-199`.
* **Discrepancy Description:** Fallos de despacho antes de enviar (`503 no_device`, `sending_disabled`, `502`) consumen cooldown y cuota diaria de destinatario pese a no enviar SMS.
* **Rationale:** Verificado; un fallo transitorio bloquea reintentos 60 s y consume cupos de 10/día (con 1/día bloquea el día).
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeFailedDispatchConsumesCooldown` y `TestProbeFailedDispatchConsumesRecipientDailyLimit` (`evidence/probes-output.txt`).
* ***Proposed Edit:*** No aplicado. Dirección: excluir solicitudes con job fallido en `dispatch` de esos contadores (o separar límite anti-ráfaga del cupo de OTP).

### [Issue 6] [`goldfish-core` / `goldfish-pool`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-05` — `internal/service/service.go:300-306,326-364`, `internal/service/service_test.go:258-272`.
* **Discrepancy Description:** Un `503` de despacho deja la `Idempotency-Key` atascada para siempre y el mensaje no indica usar una key nueva (el 502 sí).
* **Rationale:** Un cliente idempotente no se recupera al volver los teléfonos; con AUD-04, la nueva key choca con cooldown/cuota.
* ***AI Suggestion:*** ESCALATE
* ***Justification:*** Decisión de contrato/producto; la prueba existente codifica el replay del 503. Sonda `TestProbeIdempotencyStuckAfterNoDevice` (`evidence/probes-output.txt`).
* ***Proposed Edit:*** No aplicado. Dirección: liberar/reintentar la key si no hubo envío, o documentar y devolver «usa nueva Idempotency-Key» en 503.

### [Issue 7] [`goldfish-core`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-06` — `internal/store/cost.go:29-42`, `internal/service/service.go:222-238`, `internal/store/devices.go:413-428`.
* **Discrepancy Description:** `MaxEffectiveSMSCost` toma overrides de todas las SIM, incluidas inactivas/ausentes/inelegibles; bloquea presupuestos con falsos `429 app_budget_exceeded`/`global_budget_exceeded`.
* **Rationale:** Verificado con SIM inactiva con override 100 CUP y app con presupuesto 50 CUP y SIM elegible de 1 CUP.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Sonda `TestProbeInactiveSIMOverrideBlocksBudget` (`evidence/reviews/goldfish-core.md`, `evidence/goldfish-core-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: calcular reserva solo con SIM potencialmente elegibles para la app.

### [Issue 8] [`goldfish-core` / `goldfish-web`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-07` — `internal/otp/otp.go:266-284`, `internal/store/templates.go:23-41`, `internal/service/service.go:241-252`, `web/static/js/app.js:99,113-128`.
* **Discrepancy Description:** Una plantilla válida al guardar puede superar 160 caracteres y romper todos los envíos (`500 template_invalid`) tras cambiar dígitos o TTL (global/app).
* **Rationale:** Validación con muestra fija (`minutes=5`) vs render real; no crea solicitud/job ni aparece en logs.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeSettingsDigitsChangeBreaksExistingTemplate` (`evidence/probes-output.txt`) y `TestProbeTemplateBreaksAfterTTLChange` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: validar contra el peor caso efectivo y revalidar al cambiar ajustes/overrides.

### [Issue 9] [`goldfish-pool`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-08` — `internal/pool/manager.go:163-176,206-212,509,528-560`.
* **Discrepancy Description:** `routeWaiter` busca el waiter y suelta el lock antes de enviar; el despacho puede eliminar el waiter y drenar antes del envío, perdiendo `job_sent`/`job_failed` en un canal huérfano; canal lleno descarta pero devuelve `true`.
* **Rationale:** Verificado con hook temporal en copia; el job queda `queued` y luego falla por expiración aunque el SMS salió.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeRouteWaiterOrphanInstrumented` (`evidence/goldfish-pool-probes.log`); ventana estrecha (0/200000 sin instrumentar).
* ***Proposed Edit:*** No aplicado. Dirección: atómico lookup+envío/cierre con `waitersMu` y devolver `false` para `handleUnrouted` si no se entregó.

### [Issue 10] [`goldfish-pool` / `goldfish-android`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-09` — `android/.../WorkerService.kt:54,121-128,329-332,452-495`, `JobStore.kt:126-145`, `Wire.kt:43-54`, `internal/pool/manager.go:659-666`, `internal/store/otp_jobs.go:452-470`.
* **Discrepancy Description:** `sweepStaleSending` convierte un `sending` ambiguo (>120 s) en `job_failed "interrupted"` definitivo; el servidor falla OTP para siempre e ignora SENT/DELIVERY tardíos.
* **Rationale:** Un SMS posiblemente entregado queda inutilizable para verify (409) y sin costo; el comentario del propio worker lo llama ambiguo.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeAmbiguousInterruptedFailsJob` (`evidence/goldfish-pool-probes.log`) + traza Android.
* ***Proposed Edit:*** No aplicado. Dirección: tratar fallos post-`job_started`/interrupted como ambiguos reconciliables/expirables, no como fallo definitivo.

### [Issue 11] [`goldfish-pool` / `elephant`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-10` — `internal/pool/manager.go:499-522`, `README.md:51-55`, `docs/design/opencuotp-v1.md:86-91`.
* **Discrepancy Description:** `job_failed` explícito después de `hub.Send(commit)==true` provoca failover a otra SIM, contradiciendo la invariante de no reasignar tras el commit.
* **Rationale:** Riesgo de SMS duplicado/doble costo si el fallo es ambiguo o cambian los tiempos; documentación contradictoria.
* ***AI Suggestion:*** ESCALATE
* ***Justification:*** `TestProbePostCommitJobFailedFailsOver` (`evidence/probes-output.txt`): intento 1 falla post-commit, SIM 2 envía, outcome sent.
* ***Proposed Edit:*** No aplicado. Dirección: decidir contrato (solo failover pre-envío garantizado), tratar `job_failed` post-commit como ambiguo, alinear README/diseño.

### [Issue 12] [`goldfish-web`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-11` — `web/handlers_apps.go:83-91,163-179`, `web/handlers_devices.go:144-159,224-246`.
* **Discrepancy Description:** POST de crear app/teléfono y rotar/generar códigos responde 200 con la página directamente (sin PRG); recargar re-ejecuta y rota la key recién mostrada o duplica registros.
* **Rationale:** Flujo real de administración permite invalidar la key copiada o duplicar app/dispositivo.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeNonPRGRotateAndCreate` (`evidence/goldfish-web-probes.log`): 2º POST crea app duplicada; 2ª rotación invalida key mostrada (401).
* ***Proposed Edit:*** No aplicado. Dirección: PRG con flash de un solo uso/página no reenviable o idempotencia/confirmación explícita.

### [Issue 13] [`goldfish-web`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-12` — `web/server.go:327-343,104,119,122`, `web/templates/overview.html:22`, `devices.html:13`, `device_detail.html:6`, `login.html:1-58`.
* **Discrepancy Description:** Sesión vencida durante el poll HTMX: el parcial redirige 303 a `/login`, htmx sigue y swap-ea la página completa de login dentro del panel en vivo.
* **Rationale:** Dashboard queda híbrido/roto con polling activo sin redirección limpia.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeSessionExpiredPartial` (`evidence/goldfish-web-probes.log`): parcial sin sesión → 303 → 200 HTML completo de login.
* ***Proposed Edit:*** No aplicado. Dirección: devolver `HX-Redirect: /login` (o 401 con `HX-Redirect`) en peticiones HTMX/parciales.

### [Issue 14] [`goldfish-android` / `goldfish-pool`] - Severity: Major (P2 moderado)
* **Affected Scope:** `AUD-17` — `android/.../WorkerService.kt:89-91,110-131,274,346-358,409-414,483-495`.
* **Discrepancy Description:** `recoverCommittedJobs()` corre en `onCreate` con `serverOffsetMs=0` (reloj del teléfono) antes de `welcome`; decisiones de expiración de jobs `committed` usan reloj local.
* **Rationale:** Con reloj adelantado se descarta un job vigente; con reloj atrasado se envía un OTP ya vencido; contradice la afirmación de `server_time` en recovery.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Traza de código verificada por ambos revisores (`evidence/reviews/goldfish-android.md` F2, `goldfish-pool.md` EGM-POOL-09); impacto condicional a desfase de reloj.
* ***Proposed Edit:*** No aplicado. Dirección: diferir expiración de recuperación hasta tener `serverOffsetMs` y emitir estado consistente.

### [Issue 15] [`goldfish-core` / `elephant`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-13` — `internal/store/settings.go:183-191`, `web/handlers_metrics.go:64-72,104-113`.
* **Discrepancy Description:** En DST de primavera de La Habana `DayBounds` produce cubetas de 23 h desplazadas y deja una hora local sin cubeta; métricas muestran fecha equivocada y el tope de 92 días admite 93.
* **Rationale:** Afecta cuotas/presupuestos/límite SIM/métricas una hora al año; verificado empíricamente.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeDayBoundsDST`, `TestProbeMetricsRangeDSTOffByOne` (`evidence/probes-output.txt`) y `TestProbeMetricsSingleDayDSTLabel` (`evidence/probe-dst-metrics.txt`).
* ***Proposed Edit:*** No aplicado. Dirección: calcular inicio/fin de día local explícitamente y contar días por calendario.

### [Issue 16] [`goldfish-pool`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-14` — `internal/service/service.go:398-411,474-478`, `internal/store/otp_jobs.go:508-522`.
* **Discrepancy Description:** Un OTP vencido sin enviar termina como `expired` o `failed` según si Verify o `ExpireStale` corre primero; Verify devuelve 410 o 409.
* **Rationale:** Estado público no determinista para el mismo resultado lógico.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeExpiredQueuedStatusDivergence` (`evidence/goldfish-pool-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: unificar estado terminal y mapeo de errores independientemente del orden.

### [Issue 17] [`goldfish-pool`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-15` — `internal/service/service.go:125-149,326-364`.
* **Discrepancy Description:** Cambiar `allowed_prefixes` rompe el replay idempotente: misma key/payload devuelve 400 `disallowed_prefix` en vez de la misma solicitud.
* **Rationale:** La promesa de idempotencia cambia por una política mutable posterior.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeReplayBrokenByPrefixChange` (`evidence/goldfish-pool-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: resolver replay tras normalización sintáctica y antes de validar prefijos mutables.

### [Issue 18] [`goldfish-pool` / `elephant`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-16` — `internal/pool/manager.go:77-95,358-538`, `internal/store/queries.go:303-323`, `android/.../WorkerService.kt:346-358,483-495,503-520`, `JobStore.kt:205-217`.
* **Discrepancy Description:** No hay recuperación al arrancar para jobs `queued` huérfanos tras reinicio del servidor; en Android `accepted`/`committed` no se reconcilian al reconectar si se pierde commit/estado local.
* **Rationale:** El cliente queda 202 pending hasta TTL sin SMS; los jobs `queued` retienen cuota/presupuesto. (Parte servidor verificada por código; pérdida de commit en dispositivo SUSPECTED.)
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `evidence/reviews/goldfish-pool.md` (EGM-POOL-08), `evidence/static-checks.txt`.
* ***Proposed Edit:*** No aplicado. Dirección: reconciliación/redespacho seguro de jobs `queued` sin intento y reanuncio Android de no terminales al reconectar.

### [Issue 19] [`goldfish-core`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-18` — `internal/service/service.go:248`, `internal/otp/otp.go:253-263`.
* **Discrepancy Description:** `{minutes}` redondea TTL hacia arriba (30 s → «1 min», 90 s → «2 min»).
* **Rationale:** El texto del SMS sobreestima el vencimiento real.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeTTLMinutesRounding` (`evidence/reviews/goldfish-core.md`).
* ***Proposed Edit:*** No aplicado. Dirección: formato exacto o restringir TTL a múltiplos de 60 s.

### [Issue 20] [`goldfish-core`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-19` — `internal/store/settings.go:37-43,63-65`, `web/handlers_settings.go:56`.
* **Discrepancy Description:** Zona horaria vacía se acepta y guarda como UTC (Go `time.LoadLocation("")` devuelve UTC sin error).
* **Rationale:** Desplaza 4–5 h las ventanas diarias de límites/métricas respecto a La Habana.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeEmptyTimezoneAccepted` (`evidence/reviews/goldfish-core.md`).
* ***Proposed Edit:*** No aplicado. Dirección: rechazar zona vacía o aplicar explícitamente el default documentado.

### [Issue 21] [`goldfish-core`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-20` — `internal/store/migrations/0001_init.sql:109-178`, `internal/store/otp_jobs.go:499-525`, `internal/pool/manager.go:77-95`.
* **Discrepancy Description:** Sin retención/purga de `otp_requests`, `sms_jobs` ni `sms_attempts`; sin UI para borrar datos de prueba.
* **Rationale:** Crecimiento y conservación indefinida de PII/costos; no hay límite ni limpieza; el brief ya reporta los fallidos de prueba persistidos.
* ***AI Suggestion:*** ESCALATE
* ***Justification:*** Ausencia verificada por búsqueda de `DELETE FROM` (`evidence/static-checks.txt`); política de retención a decidir por el dueño.
* ***Proposed Edit:*** No aplicado. Dirección: definir política de retención con purga/anonymización y herramienta admin segura.

### [Issue 22] [`goldfish-core` / `goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-21` — `internal/store/queries.go:30-36,45-81`, `web/templates/overview.html:59-62,137-139`, `metrics.html:39-41,68-90`.
* **Discrepancy Description:** La tasa de verificación incluye solicitudes fallidas de despacho en el denominador y el embudo omite esos fallos (producción 60 % vs 100 % de enviados verificados).
* **Rationale:** La etiqueta sin contexto sugiere caída de usuarios; decisión de KPI.
* ***AI Suggestion:*** ESCALATE
* ***Justification:*** `TestProbeVerifyRateIncludesFailedDispatch` (`evidence/probes-output.txt`) y `TestProbeMetricsUnknownAppAndRate` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: decidir denominador y mostrar «verificados/enviados» + fila de fallidos de despacho, o documentar la definición.

### [Issue 23] [`goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-22` — `web/handlers_overview.go:61-72`, `web/templates/overview.html:6-7,133-134,150-167`.
* **Discrepancy Description:** El Resumen cuenta SIM «listas/activas» aunque el dispositivo esté pausado/revocado/offline o la SIM ausente.
* **Rationale:** Sobreestima capacidad real de envío y marca onboarding completado.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeOverviewActiveSims` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: separar «configurada/activa» de «lista para enviar» (dispositivo activo+online, SIM presente, cupo).

### [Issue 24] [`goldfish-web` / `elephant`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-23` — `web/handlers_logs.go:58-82`, `web/templates/layout.html:113-116`.
* **Discrepancy Description:** Fechas invertidas en logs intercambian datos pero inputs/URL conservan fechas invertidas; avisos no fatales se muestran como error «No se pudo completar».
* **Rationale:** El admin no ve qué rango se consultó; verificado con sonda.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeLogFiltersInvertedDatesNotReflected` (`evidence/probes-output.txt`) y `TestProbeLogsInvertedDates` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: actualizar `f.From`/`f.To` tras intercambiar y usar alerta no-error para warnings.

### [Issue 25] [`goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-24` — `web/handlers_logs.go:136-148`, `web/templates/logs.html:51,54,97-101`.
* **Discrepancy Description:** Página de logs fuera de rango muestra «No hay registros con estos filtros» y oculta paginación aunque existan filas.
* **Rationale:** Estado vacío engañoso; el usuario debe editar URL o perder filtros.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeLogsOutOfRangePage` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: clampear página a `Pages` o estado específico con enlaces de navegación.

### [Issue 26] [`goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-25` — `web/handlers_logs.go:41-45`, `web/handlers_metrics.go:30-34,183-190`, `web/templates/logs.html:8-11`, `metrics.html:8-11,32`.
* **Discrepancy Description:** `app` inexistente devuelve datos en cero mientras la UI muestra «Todas»/«Todas las apps».
* **Rationale:** Un enlace viejo/typo parece falta de datos global en vez de app desconocida.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeLogsUnknownAppAndPlain404` y `TestProbeMetricsUnknownAppAndRate` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: validar existencia de app y avisar/ignorar coherentemente en logs/métricas/CSV.

### [Issue 27] [`goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-26` — `internal/store/apps.go:177-179`, `web/handlers_apps.go:192-195`, `web/templates/layout.html:103-108`.
* **Discrepancy Description:** El toast de error al borrar app con historial muestra el prefijo interno `conflict:`.
* **Rationale:** Texto interno en inglés en UI española; otros handlers sí traducen `ErrConflict`.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeAppDeleteConflictMessage` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: mapear `store.ErrConflict` a mensaje limpio en `handleAppDelete`.

### [Issue 28] [`goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-27` — `web/templates/layout.html:56-70`, `overview.html:22`, `devices.html:13`, `device_detail.html:6-8,19-84`.
* **Discrepancy Description:** El refresco HTMX deja obsoletos reloj/topbar/sidebar y las cards de SIM en detalle de teléfono; `#live-dot` no existe.
* **Rationale:** El worker puede conectar/reportar SIM y la UI de configuración sigue diciendo «Sin SIM reportadas».
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Inspección de plantillas/parciales; `evidence/reviews/goldfish-web.md` WEB-11.
* ***Proposed Edit:*** No aplicado. Dirección: incluir chrome en parciales/out-of-band, parcializar cards de SIM y limpiar `#live-dot`.

### [Issue 29] [`goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-28` — `web/server.go:165-178`, `web/handlers_apps.go`, `web/handlers_devices.go`, `web/handlers_logs.go:172-174`.
* **Discrepancy Description:** IDs inválidos en páginas admin devuelven el 404 de texto plano de Go en vez de la página 404 estilizada.
* **Rationale:** UX inconsistente, sin layout ni enlace de vuelta.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestProbeLogsUnknownAppAndPlain404` (`evidence/goldfish-web-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: centralizar los 404 admin en el renderizador `page_not_found`.

### [Issue 30] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-30` — `android/.../data/JobStore.kt:136-183`, `net/Wire.kt:43-67`.
* **Discrepancy Description:** Si `DELIVERED`/`DELIVERY_FAILED` se procesa antes que `SENT`, `markSent`/`markFailed` devuelven false; se pierde el código crudo SENT y se reenvía `result_code: 0`; un fallo SENT tardío se enmascara.
* **Rationale:** Contradice el contrato de reportar códigos crudos; el orden ya se observó en campo (Redmi 8).
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `sim_jobstore.py` (`evidence/goldfish-android-jobstore-sim.log`).
* ***Proposed Edit:*** No aplicado. Dirección: permitir registrar `sent_code` aunque el estado sea `delivered`/failed por recibo, o persistir códigos crudos independientemente del estado.

### [Issue 31] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-31` — `WorkerService.kt:366-383`, `WorkerLog.kt:14-15`, `MainActivity.kt:477-485,517-522`, `Prefs.kt:82-84`, `BootReceiver.kt:8-19`.
* **Discrepancy Description:** «Token rechazado» solo vive en memoria; tras morir el proceso la UI dice «Servicio detenido manualmente» y «Iniciar servicio» entra en bucle 401/403 sin indicar re-emparejar.
* **Rationale:** Estado operativo engañoso en el flujo de recuperación; el teléfono queda offline tras reiniciar sin pista.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Traza de código (`evidence/reviews/goldfish-android.md` F4).
* ***Proposed Edit:*** No aplicado. Dirección: persistir el motivo de rechazo en `Prefs` y derivar de ahí UI/bloqueo hasta re-emparejar.

### [Issue 32] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-32` — `android/.../data/JobStore.kt:205-229`, `WorkerService.kt:55,503-520`.
* **Discrepancy Description:** `listReplayable` ordena `updated_at ASC LIMIT 500`: con >500 terminales en 24 h omite los más recientes; `prune()` solo corre en arranque/reconexión.
* **Rationale:** Puede omitir justo los SENT/DELIVERED no sincronizados tras una desconexión (latente con límites por defecto).
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `sim_jobstore.py` (`evidence/goldfish-android-jobstore-sim.log`): 501 filas → `att500` omitida.
* ***Proposed Edit:*** No aplicado. Dirección: priorizar los más recientes/no sincronizados o paginar, y podar periódicamente.

### [Issue 33] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `AUD-33` — `android/.../service/WorkerService.kt:133-143,216-223,346-358`; `MainActivity.kt:164`, `SmsStatusReceiver.kt:54`.
* **Discrepancy Description:** `onStartCommand` siempre pone la notificación en «Conectando con el servidor…» aunque ya esté conectado; `ensureConnection` retorna temprano y no restaura «Conectado y escuchando».
* **Rationale:** Notificación persistente engañosa tras abrir la app o recibir un SMS; cosmético.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Traza de código (`evidence/reviews/goldfish-android.md` F6).
* ***Proposed Edit:*** No aplicado. Dirección: elegir texto según `connected` o refrescar notificación al estar conectado.
