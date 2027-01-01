# Resolución del juez — Auditoría 2026-12-31

**Auditoría evaluada:** `docs/audits/2026-12-31/` sobre commit `a38a039`.
**Código corregido:** `5f85f12` (core/store/service/pool), `e4ff82b` (web),
`9b77b43` (Android v1.0.3), más los commits de documentación de esta resolución.
**Fecha:** 31 dic 2026.

## Veredicto global

Se revisaron los 33 hallazgos (2 P1, 12 P2, 19 P3) contra el código, las sondas de la
auditoría y el contrato funcional. **Los 33 se admiten como correctamente auditados; 0 se
rechazan.** Cuatro tenían una decisión de producto/contrato (AUD-05, AUD-10, AUD-20,
AUD-21); se resolvió cada una de forma explícita, documentada y probada. El drift
documental del informe también quedó corregido.

| ID | Veredicto | Resolución aplicada | Evidencia principal |
|---|---|---|---|
| AUD-01 (P1) | Admitido | Inputs de dinero con `TF.MoneyInput` (hasta 4 decimales) en Ajustes, presupuesto de app y overrides de SIM; textos siguen a 2 decimales. La fórmula lateral muestra el valor exacto. | `web/format.go`, plantillas; `TestAuditMoneyPrecisionRoundTrip` |
| AUD-29 (P1) | Admitido | Watchdog de handshake de 15 s (solo fase de conexión), IDs de intento monótonos y socket asignado con protección; callbacks viejos no pisan intentos nuevos; timeout/cancelación limpian `connecting` y reintentan. | `WorkerService.kt`; `assembleDebug`/`assembleRelease` OK |
| AUD-02 | Admitido | Reservas de SIM/dispositivo persistidas en SQLite (`AttemptReservations`: intentos abiertos de jobs `queued`); `pickCandidate` + `CreateAttempt` bajo el mismo lock; se eliminan los mapas en memoria y `release`. Un ambiguo retiene la reserva hasta resolverse/expirar. | `internal/store/otp_jobs.go`, `internal/pool/manager.go`; `TestAuditAmbiguousAttemptKeepsReservationAndReconcilesLateSent` |
| AUD-03 | Admitido | `ExpireStale` deja ambiguos los intentos `committed/started` durante 10 min de gracia; un SENT tardío reconcilia jobs `failed/dispatch/expired`; OTPs verificados con job `queued` se reconcilian a `sent/delivered` con costo; `MarkAttemptSent` acepta SENT tardío. | `otp_jobs.go`, `manager.go`; `TestAuditExpiryAmbiguityAndLateReconciliation`, `TestAuditVerifiedQueuedJobReconciles` |
| AUD-04 | Admitido | Cooldown y cupo diario del destinatario excluyen solicitudes cuyo job falló en `failure_stage='dispatch'`; solo cuentan solicitudes que llegaron a despacho. | `LastOTPRequestTime`, `CountOTPRequestsByPhoneInRange`; `TestAuditFailedDispatchDoesNotConsumeCooldownOrRecipientQuota`, `TestAuditDispatchFailuresDoNotConsumeLimits` |
| AUD-05 | Admitido — decisión de contrato | La `Idempotency-Key` sigue siendo terminal si la solicitud falló antes de enviar (replay devuelve el mismo error), pero todos los `503/502` de despacho indican explícitamente «usa una nueva Idempotency-Key»; documentado en README/diseño. Al no consumir cooldown/cupo (AUD-04), el reintento con key nueva funciona. | `service.go`, `service_test.go`, `TestAuditFailedDispatchDoesNotConsumeCooldownOrRecipientQuota` |
| AUD-06 | Admitido | Presupuesto reserva con `MaxEffectiveSMSCostForApp`: máximo costo efectivo solo entre SIM elegibles (activas, presentes, con número, cupo, dispositivo activo y ruta permitida). Inactivas/ausentes/pausadas/revocadas/de otra app sin fallback no bloquean. | `internal/store/cost.go`; `TestAuditIneligibleSIMOverridesDoNotBlockBudget`, `TestAuditMaxEffectiveSMSCostForApp` |
| AUD-07 | Admitido | `ValidateTemplate(body, digits, minutes)` valida con los valores efectivos de la app; `UpdateSettings`/`UpdateApp` rechazan cambios de dígitos/TTL que invaliden cualquier plantilla existente; el preview JS usa `data-tpl-digits`/`data-tpl-minutes` efectivos. | `otp.go`, `templates.go`, `settings.go`, `apps.go`, `app.js`, `apps.html`; `TestAuditTemplateValidationOnSettingsChange`, `TestAuditTemplatePreviewUsesEffectiveValues` |
| AUD-08 | Admitido | `routeWaiter` envía bajo el mismo lock que `removeWaiter`; si el canal está lleno o el waiter ya no existe devuelve `false` y el evento va a `handleUnrouted` (no se pierde). | `manager.go`; `TestAuditRouteWaiterReturnsFalseWhenClosedOrFull` |
| AUD-09 | Admitido | Worker: `sweepStaleSending` ya no marca `failed/interrupted` ni emite `job_failed`; refresca `updated_at` y deja la fila ambigua para SENT/DELIVERED tardío. Servidor: `job_failed` con motivo `interrupted` se trata como ambiguo (pending), sin fallar OTP ni liberar reserva. | `WorkerService.kt`, `JobStore.kt`, `manager.go`; `TestAuditInterruptedFailureIsAmbiguous`; simulación SQLite |
| AUD-10 | Admitido — decisión de contrato | Después de encolar `job_commit` no hay failover: un `job_failed` posterior falla intento/job/OTP de forma terminal; solo se reasigna antes del commit. README, diseño y README del pool actualizados. | `manager.go`; `TestAuditPostCommitFailureDoesNotFailover` |
| AUD-11 | Admitido | PRG (303) al crear app/teléfono, rotar API key y generar código de emparejamiento; el secreto se guarda en `revealStore` de un solo uso (15 min) y se muestra una vez en el GET destino. Recargar no duplica ni rota de nuevo. | `server.go`, `handlers_apps.go`, `handlers_devices.go`; `TestAuditPRGOneTimeSecrets` |
| AUD-12 | Admitido | `requireAdmin` responde `401` + `HX-Redirect: /login` a peticiones HTMX sin sesión; las no-HTMX mantienen `303 /login`. No se inyecta el login en el parcial. | `server.go`; `TestAuditHTMXSessionExpiryUsesHXRedirect` |
| AUD-13 | Admitido | `LocalDayStart`/`DayBoundsForDate` resuelven medianoche inexistente por DST (La Habana 2026-03-08 empieza 01:00; día 23 h; 7-mar 24 h; 1-nov 25 h); `CalendarDaysInclusive` calcula el tope de 92 días por fecha; métricas y logs usan estos helpers y etiquetas correctas. | `settings.go`, `handlers_metrics.go`, `handlers_logs.go`; `TestAuditDayBoundsAndCalendarDays` |
| AUD-14 | Admitido | Un OTP vencido sin enviar termina siempre `expired` y Verify responde `410 otp_expired`, sin importar si Verify o `ExpireStale` corre primero; fallo definitivo de despacho sigue `failed`/409. | `otp_jobs.go`, `service.go`; `TestAuditExpiredUnsentOTPIsDeterministic` |
| AUD-15 | Admitido | El replay de idempotencia se evalúa tras normalizar el teléfono y antes de `allowed_prefixes`, cooldown y cuotas; cambiar prefijos no rompe keys ya aceptadas. | `service.go`; `TestAuditReplaySurvivesAllowedPrefixChange` |
| AUD-16 | Admitido | `RecoverOrphanedQueuedJobs` al arrancar: reconcilia verificados, cierra intentos pre-commit y falla jobs sin intento `committed/started` como `failed/dispatch/server_restart`; deja ambiguos los `committed/started`. Android recupera `committed` en cada `welcome`/`config` (no solo en `onCreate`). | `otp_jobs.go`, `manager.go`, `WorkerService.kt`; `TestAuditReservationsAndStartupRecovery` |
| AUD-17 | Admitido | `recoverCommittedJobs` ya no corre en `onCreate`; se ejecuta una vez por conexión tras `welcome`/`config` con `server_time` conocido; al marcar expirado hace `pushJobState` inmediato. | `WorkerService.kt`; builds OK |
| AUD-18 | Admitido | TTL validado en minutos enteros (60–3600, múltiplo de 60); `{minutes} = ttl/60` es exacto; UI y validaciones actualizadas. | `settings.go`, `apps.go`, `service.go`, plantillas; `TestAuditSettingsTTLAndTimezoneValidation` |
| AUD-19 | Admitido | Zona horaria vacía/espacios se rechaza; se recorta y valida con `time.LoadLocation`. | `settings.go`; `TestAuditSettingsTTLAndTimezoneValidation` |
| AUD-20 | Admitido — decisión de producto | Retención automática configurable `RETENTION_DAYS` (default 90; 0 desactiva) que purga solicitudes terminales antiguas con sus jobs/intentos por cascada, sin tocar pendientes ni jobs en cola. Documentado en README/.env.example/diseño. Sin UI manual de borrado (se cubre con retención). | `config.go`, `manager.go`, `otp_jobs.go`; `TestAuditPurgeOldOTPRequests` |
| AUD-21 | Admitido — decisión de producto | Tasa de verificación = `verificados / enviados`; el Resumen lo etiqueta «de enviados»; el embudo añade fila «Fallidos al envío» y porcentajes explícitos (de solicitudes / de enviados); «Por app» usa la misma tasa. | `queries.go`, `overview.html`, `metrics.html`; `TestAuditMetricsRateFunnelAndDeviceBreakdown` |
| AUD-22 | Admitido | «SIM listas»/`ActiveSims` exige SIM activa, presente, con número, cupo restante y dispositivo activo y en línea; una SIM pausada/ausente ya no cuenta ni completa el paso de onboarding. | `handlers_overview.go`; `TestAuditOverviewReadySimsExcludesPausedDevice` |
| AUD-23 | Admitido | Fechas invertidas se intercambian también en `F.From`/`F.To` (inputs y paginación); avisos no fatales de logs/métricas se renderizan con `inline_notice` (`alert-warn`), no como error. | `handlers_logs.go`, `handlers_metrics.go`, `layout.html`; `TestAuditLogsFiltersPagesAndUnknownIDs` |
| AUD-24 | Admitido | Página fuera de rango se ajusta a `Pages` y se vuelve a consultar; se muestran filas reales y paginación, sin estado vacío falso. | `handlers_logs.go`; `TestAuditLogsFiltersPagesAndUnknownIDs` |
| AUD-25 | Admitido | `app` inexistente devuelve 404 estilizado en logs, métricas y CSV (no datos vacíos ni «Todas»); no exporta ceros engañosos. | `handlers_logs.go`, `handlers_metrics.go`; `TestAuditLogsFiltersPagesAndUnknownIDs` |
| AUD-26 | Admitido | `handleAppDelete` mapea `store.ErrConflict` a un mensaje limpio en español; desaparece el prefijo `conflict:` del toast. | `handlers_apps.go`; `TestAuditDeleteAppConflictCleansToast` |
| AUD-27 | Admitido | Parciales incluyen OOB (`chrome_oob`) para reloj, pill «En vivo» y contador del sidebar; `#live-dot` existe; el detalle de teléfono tiene parcial `#sims-live` (`/partials/devices/{id}/sims`) que se pausa si hay foco o cambios sin guardar (`canRefreshSims` + `data-dirty`). | `layout.html`, `handlers_devices.go`, `device_detail.html`, `app.js`; `TestAuditDevicePartialsAndChrome` |
| AUD-28 | Admitido | Todos los 404 de rutas admin usan `s.notFound` (página 404 estilizada) en lugar de `http.NotFound` de texto plano; API/worker conservan JSON. | `server.go`, handlers; `TestAuditLogsFiltersPagesAndUnknownIDs` |
| AUD-30 | Admitido | Worker guarda `sent_code` crudo aunque `delivered`/`failed` por entrega haya llegado primero (`markSent`/`markSendFailed`); `Wire` emite el código real (0 solo como fallback legado). Fallo SENT tras delivery conserva estado delivered y registra el código crudo. | `JobStore.kt`, `Wire.kt`, `SmsStatusReceiver.kt`; simulación SQLite + builds |
| AUD-31 | Admitido | `Prefs.authRejected` persiste el rechazo 401/403 (junto a `workerEnabled=false`); `ensureRunning`/arranque lo respetan; la UI y el botón de servicio lo reflejan aunque muera el proceso; se limpia al re-emparejar/desvincular/cambiar URL. | `Prefs.kt`, `WorkerService.kt`, `MainActivity.kt`; builds OK |
| AUD-32 | Admitido | `listReplayable` toma los 500 terminales más recientes (`ORDER BY updated_at DESC LIMIT 500`) y los devuelve en orden cronológico; `prune()` también corre en cada heartbeat. | `JobStore.kt`, `WorkerService.kt`; simulación SQLite + builds |
| AUD-33 | Admitido | `onStartCommand` elige «Conectado y escuchando» si ya está conectado y refresca la notificación; no vuelve a «Conectando…» al abrir la app o recibir SMS. | `WorkerService.kt`; builds OK |

## Drift documental resuelto

- **Failover tras commit / reasignación:** `README.md`, `docs/design/opencuotp-v1.md` e
  `internal/pool/README.md` ahora describen el contrato real (sin failover tras commit;
  `job_failed` terminal; ambiguo con reserva persistente; gracia de expiración).
- **Presupuesto diario:** documentado como máximo costo efectivo entre SIM elegibles
  (`MaxEffectiveSMSCostForApp`), no «costo global estimado».
- **Desglose por dispositivo:** implementado `MetricsByDevice` y sección «Por teléfono» en
  Métricas; métricas por app/SIM/día ya existían.
- **DST / rango de 92 días:** código y documentación de métricas/logs alineados con
  `DayBoundsForDate` y `CalendarDaysInclusive`.
- **Dinero a 4 decimales:** inputs y ayuda de Ajustes/Apps/SIM conservan la precisión.
- **Replay / expiración / autenticación Android:** `android/README.md` y
  `docs/design/opencuotp-v1.md` describen el watchdog de handshake, recuperación tras
  `server_time`, estados ambiguos, `sent_code` crudo, `authRejected` persistido y replay de
  los 500 más recientes.
- **`docs/egm/audit-brief.md`:** corregido el origen de `otp_secret` (SQLite
  `app_secrets`, no variable de entorno).
- **`docs/egm/review-goldfish.md`:** las afirmaciones de recuperación con hora del
  servidor y rechazo de autenticación en UI ahora son ciertas tras AUD-17/AUD-31.

## Verificación global

- `gofmt -w cmd internal web`; `go test -count=1 ./...` → `otp`, `pool`, `service`,
  `store`, `web` todos `ok` (incluye nuevos `audit_fixes_test.go` en store, service y web).
- `go vet ./...` → sin hallazgos.
- Android: `.\gradlew.bat assembleDebug assembleRelease --console=plain` →
  `BUILD SUCCESSFUL`; versión `1.0.3` / `versionCode 4`; 0 marcadores de mojibake en
  fuentes y recursos; simulación SQLite independiente de JobStore/Wire: `ALL ASSERTIONS PASSED`.
- Producción: redeploy Railway `SUCCESS`; asset `app.css?v=20261231d`; `/healthz` →
  `{"online_devices":2,"status":"ok"}`; capturas de Resumen, Métricas, Ajustes y Teléfono
  revisadas sin errores 500 (incluye nueva fila de fallidos, tasa 100 % de enviados,
  desglose «Por teléfono» y valor `5.5556` visible en Ajustes).

## Límites y notas honestas

- La auditoría de seguridad (authn/authz, CSRF/XSS, secretos, cadena de suministro) estaba
  fuera del alcance de esta auditoría; sigue recomendada como revisión separada.
- El APK v1.0.3 está compilado y firmado en
  `android/app/build/outputs/apk/release/app-release.apk`, pero **no se instaló en los
  teléfonos** durante esta resolución porque no estaban conectados por ADB al momento de
  cerrar (`adb devices` vacío). El backend sigue siendo compatible con v1.0.1/v1.0.2; al
  conectar los equipos conviene instalar v1.0.3 para llevar el watchdog y la persistencia
  de auth rechazada a producción.
- Android no tiene arnés de tests instrumentados; las correcciones de JobStore/Wire se
  verificaron con simulación SQLite y las de WorkerService con compilación + revisión
  estática.

## Actualización post-auditoría (1 ene 2027)

- **AUD-27 residual:** el panel de emparejamiento está envuelto en `#pairing-live` con
  `hx-get="/partials/devices/{id}/pairing"` cada 5 s; mientras hay código/QR visible queda
  bloqueado (`data-code-lock` + `canRefreshPairing`) y se libera al vencer. Parcial nuevo
  `handleDevicePairingPartial` + `pairing_live_partial`; cubierto por
  `TestAuditDevicePartialsAndChrome`.
- **AUD-30 residual:** `MarkAttemptSent` reconcilia `sent_result_code` cuando el intento ya
  estaba `sent` (replay de un worker viejo con `0` y luego código crudo real), sin cambiar
  estado ni contabilidad; `TestAuditLateSentReconcilesRawCodeOnAlreadySentAttempt`.
- **AUD-20 ampliado:** además de la retención automática (`RETENTION_DAYS=90` explícito en
  `Dockerfile`, variable fijada en Railway y test de `config.Load`), se añadió borrado
  manual de registros terminales desde el detalle (`POST /logs/{id}/delete` con CSRF y
  confirmación, cascada de job/intentos; rechaza pendientes o jobs en cola). La UI muestra
  «Limpieza» solo en terminales. `TestAuditDeleteOTPRequestTerminalOnly` y
  `TestAuditDeleteLogRecordTerminalOnly`.
- **Móvil (390×844):** navegación inferior fija de 6 accesos (sin scroll horizontal oculto),
  tablas de Registros y Métricas convertidas en tarjetas etiquetadas en móvil, títulos
  largos con `overflow-wrap:anywhere`. QA automática en navegador real: 10 páginas sin
  desbordes en local (datos ficticios) y producción; capturas en
  `docs/egm/evidence/qa-mobile/`. Flujos PRG comprobados en navegador: código de
  emparejamiento de un solo uso con bloqueo del panel, crear app no re-muestra la API key
  al recargar y borrar registro muestra toast y desaparece.
- **Android v1.0.4 / versionCode 5:** icono adaptativo (fondo naranja a sangre, sin borde
  blanco; verificado en el launcher del Redmi 8), `UrlTools` rechaza esquemas
  desconocidos, tests JVM `UrlToolsTest`/`WireTest` (11 tests) y `lintDebug`; APK firmado
  con el mismo certificado. Redmi 8 actualizado por ADB (`Success`, foreground service y
  `/healthz` 2 en línea). Redmi 15 permanece en v1.0.3 (equipo compatible); instalar
  v1.0.4 cuando se conecte por USB para actualizar el icono.
- **CI y limpieza pública:** `.github/workflows/ci.yml` ejecuta Go (gofmt, vet, tests,
  build) y Android (tests unitarios, lint, `assembleRelease`); `android/gradlew` con bit
  ejecutable; `.tmp/pool.test.exe` (artefacto de 18 MB con números reales) eliminado del
  índice de Git. Números personales en `docs/egm/audit-brief.md` y `docs/egm/checklist.md`
  sustituidos por ficticios `+53555501xx`; escaneo de secretos de `.env`/Railway contra
  archivos rastreados sin coincidencias. README raíz no se tocó (lo edita otro agente).
- **Producción:** redeploy Railway `SUCCESS`; assets `?v=20261231e`; `/healthz`
  `{"online_devices":2,"status":"ok"}`; `/partials/devices/1/pairing` devuelve el panel,
  el detalle incluye `pairing-live`/«Limpieza» y `RETENTION_DAYS=90` está fijado como
  variable de Railway. Los 5 registros de prueba de producción se conservaron (el borrado
  es manual y no se tocó sin pedirlo).
