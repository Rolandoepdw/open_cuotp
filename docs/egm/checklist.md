# EGM Checklist — OpenCuOTP v1

> **BLUF:** Sistema completo implementado y verificado de punta a punta: backend Go +
> SQLite, dashboard HTMX embebido, worker Android Kotlin y despliegue Railway con dos
> dispositivos reales conectados. Prueba real de SMS, verificación, recibos y failover
> titular→pool completados con los Redmi 15 y Redmi 8.

## Unidades de trabajo

### 1. Backend y dominio

- [x] Diseño v1 en `docs/design/opencuotp-v1.md` (modelo OTP vs job, failover sin
      duplicados, costos saldo→CUP, SIM como entidad, enrutamiento por niveles).
- [x] `internal/config` — configuración por entorno y `.env`.
- [x] `internal/otp` — código `crypto/rand`, HMAC, AES-GCM, teléfonos E.164, plantillas
      GSM-7 de un segmento, tokens/API keys/pairing codes.
- [x] `internal/store` — migración SQLite completa (`settings`, `app_secrets`, `admins`,
      `sessions`, `apps`, `sms_templates`, `devices`, `sims`, `otp_requests`, `sms_jobs`,
      `sms_attempts`), transacciones de envío/verificación, expiración, métricas, logs,
      costo efectivo y fotos de costo.
- [x] `internal/service` — envío con idempotencia, límites globales/por app/por
      destinatario, presupuestos, overrides TTL/intentos, verificación con bloqueo y
      expiración, estado consultable.
- [x] `internal/pool` — hub WebSocket, protocolo JSON, telemetría, reconciliación de SIM,
      selección titular→pool→otras apps, reservas atómicas, handshake
      offer/accept/commit/start/sent, failover solo antes de envío, eventos tardíos y
      recibos de entrega.
- [x] Pruebas: `go test -count=1 ./...` en verde (otp, store, service, pool, web).

### 2. API, worker gateway y dashboard

- [x] `web` — `POST /v1/otp/send`, `POST /v1/otp/verify`, `GET /v1/otp/requests/{id}`,
      `POST /api/worker/pair`, `GET /ws/worker`, `/healthz`.
- [x] Auth: API key hasheada por app; token de dispositivo Bearer hasheado; sesión de
      admin por cookie HttpOnly + CSRF por token en header/campo; límite de intentos de
      login; cabeceras CSP/seguridad.
- [x] Dashboard en español con identidad propia (Fraunces + Manrope + paleta petróleo/
      papel/naranja): resumen en vivo, apps/plantillas, teléfonos/SIM, registros con
      detalle e intentos, métricas + CSV, ajustes y contraseña.
- [x] HTMX para refresco en vivo; JS propio para copiar, confirmar, vista previa SMS y
      calculadora de costo saldo→CUP.
- [x] Pruebas E2E `web/web_test.go`: login/CSRF, CRUD, pairing, WS real, envío,
      entrega, verificación, idempotencia, costos 1.5 saldo × 200 CUP = 300 CUP,
      páginas, CSV, pausa/reanudación, rate limit, cambio de contraseña.

### 3. Worker Android

- [x] Proyecto Kotlin (`minSdk 26`, `targetSdk 36`, AGP 9.3.1, Kotlin 2.4.20,
      Gradle 9.5.0), release firmado con keystore local (ignorado por Git).
- [x] Servicio foreground `specialUse` + wake lock + BootReceiver + notificación.
- [x] v1.0.1: arranque directo (`directBootAware` en servicio y receivers,
      `LOCKED_BOOT_COMPLETED`); `Prefs` y `JobStore` en almacenamiento protegido por
      dispositivo con migración automática del pairing al primer desbloqueo.
- [x] v1.0.2: safe area en Android 15+ (`applyEdgeToEdgeInsets` en `MainActivity`):
      padding del `ScrollView` raíz por `systemBars | displayCutout | ime` e iconos
      oscuros de barras; en API < 35 no cambia el ajuste del sistema. Verificado en
      Redmi 15 (API 36) con capturas antes/después en `docs/egm/evidence/`.
- [x] WebSocket OkHttp con Bearer, heartbeat, backoff con jitter, callback de red,
      recuperación de `committed` y re-sincronización de terminales.
- [x] Envío dual SIM con `SmsManager` por suscripción, `SENT`/`DELIVERED` por
      `PendingIntent` explícitos, telémetro de batería/SIM/señal.
- [x] UI: vinculación manual/QR, estado, permisos, batería/autostart, iniciar/detener,
      desvincular, actividad.
- [x] `assembleDebug` y `assembleRelease` en verde; APK release 1.0.1 (versionCode 2)
      instalado en Redmi 15 (Android 16 / API 36) y Redmi 8 (Android 10 / API 29);
      Redmi 15 actualizado después a 1.0.2 (versionCode 3), Redmi 8 permanece en
      1.0.1 (Android 10 no necesita el cambio de UI). `aapt2` confirma
      `directBootAware=true`, `LOCKED_BOOT_COMPLETED` y versión 1.0.2/3.
- [x] Emparejado real contra Railway desde datos móviles cubanos sin VPN; aparece
      «En línea», batería y 2 SIM Cubacel con señal 4/4.
- [x] Recuperación tras `am force-stop`: `/healthz` pasó de 0 a 1 dispositivo en línea
      al relanzar la app.
- [x] **Prueba de SMS real** (31 dic 2026): `POST /v1/otp/send` → HTTP 200 en 2.6 s,
      `request_id otp_05d78620120ff1731048c4a9`, destino `+5355550103` (SIM 1 del Redmi 8),
      enviado desde la SIM 1 del Redmi 15 (`+5355550101`). SMS recibido:
      `KHouse: tu codigo es 610657. Vence en 5 min.`. Recibos crudos del operador:
      `SENT -1`, `DELIVERED -1`. Código incorrecto → 400; código correcto → 200
      `verified:true`; `GET` estado → `status:"verified", send_status:"delivered"`.
      Costo registrado: 2.00 saldo / 11.11 CUP; métricas: 1 solicitud, 1 enviado,
      1 entregado, 1 verificado, 100 % entrega/verificación, 11.11 CUP de gasto.
- [x] Tarifa configurada: 2 saldo por SMS y 5.5556 CUP por saldo (2000 CUP / 360 saldo,
      180 SMS por recarga → 11.11 CUP/SMS). SIM 2 del Redmi 15 (`+5355550102`) quedó
      configurada pero inactiva por no tener saldo; suavizado el aviso de «sin configurar»
      para no marcar SIM inactivas con número.
- [x] **Redmi 8 instalado, emparejado y operativo** (31 dic 2026): dispositivo id 2
      (`<redmi8-adb>`, Redmi 8, Android 10 / API 29, release 1.0.0). Antes de instalar se
      diagnosticó que las apps del teléfono se cerraban a los 1–3 s por una actualización
      corrupta de Google Play Services (`26.36.35`, dex con `Bad checksum` y
      `NoClassDefFoundError` en Dynamite). Se ejecutó `cmd package uninstall-system-updates`
      y GMS volvió a la versión de fábrica `21.06.13`; MIUI también revirtió actualizaciones
      de otras apps del sistema (Play Store, YouTube, Radio, Cuenta Xiaomi, Seguridad), sin
      perder datos. Ajustes quedó estable y sin crashes. Play Store quedó deshabilitado
      temporalmente (`pm disable-user --user 0 com.android.vending`) para evitar que
      reinyecte GMS roto. El usuario activó «Instalar vía USB» y «Depuración USB (Ajustes
      de seguridad)»; el APK se instaló por ADB confirmando el diálogo MIUI
      (`Remember my choice` + `Install`).
- [x] **Redmi 8 emparejado y configurado**: `POST /api/worker/pair` con código de un solo
      uso; worker conectado por `wss://`; permisos `SEND_SMS` y `READ_PHONE_STATE`
      concedidos y batería sin restricciones (whitelist). SIM 1 detectada (Cubacel, señal
      4/4) configurada como `+5355550103`, activa, **Pool compartido**; SIM 2 sin SIM.
      `/healthz` reporta `online_devices: 2`.
- [x] **Failover real titular→pool** (31 dic 2026): con Redmi 15 pausado desde el panel,
      `POST /v1/otp/send` (`Idempotency-Key: real-pool-test-1`) → HTTP 200 en 3.08 s,
      `otp_d8cd1300feac9fa982a548a9`, destino `+5355550103`. El SMS salió desde la SIM 1
      del Redmi 8 (pool), se recibió en el Redmi 8:
      `KHouse: tu codigo es 215056. Vence en 5 min.`; recibo crudo `SENT -1`,
      `DELIVERED -1` también en Android 10; código incorrecto → 400; correcto → 200
      `verified:true`; estado `verified` + `delivered`; costo 2.00 saldo / 11.11 CUP
      atribuido a Redmi 8. Redmi 15 reanudado (`Pausado` desaparece) y ambos en línea.
      Métricas acumuladas: 2 solicitudes, 2 enviados, 2 entregados, 2 verificados,
      100 %, 22.22 CUP / 4.00 saldo.
- [x] **Actualización a v1.0.1 en ambos equipos** (31 dic 2026): `adb install -r` con
      confirmación MIUI; el pairing migró de almacenamiento cifrado por credencial a
      protegido por dispositivo sin re-emparejar; permisos y servicio reconectados.
      En Redmi 8 fue necesario reactivar «Batería sin restricciones» tras la
      reinstalación y, en ambos, habilitar **Autostart** desde Seguridad (el
      `cmd appops set com.opencuotp.worker 10008 allow` se revirtió al reiniciar en
      MIUI 12.5; el toggle de Seguridad sí persistió).
- [x] **Arranque directo verificado en Redmi 8**: reinicio real con
      `mDreamingLockscreen=true` (sin desbloquear) → `ActivityManager: Start proc ...
      com.opencuotp.worker ... for broadcast BootReceiver` a los ~50 s, servicio
      `isForeground=true`, `/healthz` `online_devices: 2`; `MIUIOP(10008)` quedó en
      `allow`.
- [x] **Autostart verificado en Redmi 15 (HyperOS/Android 16)**: el usuario activó el
      servicio y reinició el teléfono; el worker arrancó solo por `BootReceiver`
      (`Start proc 5099:com.opencuotp.worker ... for broadcast BootReceiver`) con
      `isForeground=true`, `MIUIOP(10008): allow`, `uptime=374 s` y
      `/healthz online_devices: 2` a las 16:06:36 UTC, aún con
      `mDreamingLockscreen=true` (sin primer desbloqueo). El reinicio fue hecho por el
      usuario; el agente no reinició el Redmi 15. Después se instaló 1.0.2, se abrió
      la app y ambos equipos siguieron en línea.
- [x] **Safe area Android 15+ corregida y verificada en Redmi 15**: antes la tarjeta
      de estado y el título se solapaban con la barra de estado y los botones
      inferiores con la barra de navegación; en 1.0.2 el título queda bajo la barra de
      estado y el contenido termina sobre la barra de navegación (capturas
      `docs/egm/evidence/redmi15-safe-area-before.png` y `...-after.png`). El IME no
      se pudo probar en dispositivo real porque HyperOS no permite inyección de taps
      por ADB en esta configuración; el listener incluye `ime()`.
- [x] **E2E con v1.0.1 y bug de entrega descubierto/corregido**: con Redmi 15 pausado,
      `Idempotency-Key: v101-pool-2` → `otp_23ae9856e32dff51d8589a4c`, HTTP 200 en
      7.05 s, SMS desde SIM 1 del Redmi 8 hacia `+5355550101`, código recibido y
      verificado (400 incorrecto / 200 `verified:true`), 2.00 saldo / 11.11 CUP. El
      recibo `DELIVERED -1` llegó antes que el `SENT`; el job quedó en `sent` pese a
      tener el recibo. Se corrigió `markSent` para reconciliar el recibo ya guardado
      en el intento (`reconcileStoredDelivery`) y, tras redeploy, el replay del worker
      actualizó `otp_23ae...` a `delivered`. Métricas finales: 3/3 SMS entregados
      (100 %), 33.33 CUP / 6.00 saldo. Dos llamadas de prueba durante caídas del
      Redmi 8 devolvieron 503 `no_device` (`v101-locked`, `v101-locked-2`) y quedaron
      registradas como solicitudes fallidas: 5 solicitudes, 3 verificadas.

### 4. Despliegue

- [x] Railway proyecto `opencuotp`, servicio `opencuotp`, US East, réplica 1, volumen
      500 MB en `/data`, Dockerfile, healthcheck `/healthz`.
- [x] Dominio `https://opencuotp-production.up.railway.app` operativo; `/healthz` 200.
- [x] Variables de producción cargadas (sin exponerlas en Git); base persistida en
      `/data/opencuotp.db`; admin creado al primer arranque.
- [x] Infraestructura migrada a IaC `.railway/railway.ts`; `railway config plan` sin
      cambios pendientes. `railway.toml` eliminado.
- [x] Redeploy de verificación tras `config apply`: el worker reconectó solo y el
      volumen conservó el emparejamiento.
- [x] Capturas de revisión visual del dashboard (login, resumen, app, teléfono,
      métricas, ajustes, móvil); corregido solapamiento de la barra de guardado en
      Ajustes y textos truncados en SIM.
- [x] Ajuste visual del Resumen (31 dic): `#overview-live` pasa a columna flex con
      `gap: 20px` (16px en móvil) y se elimina el `margin-top: 2px` de
      `.overview-grid`, separando Canal de envío/Estado del sistema de las
      estadísticas y de Últimos movimientos. Verificado en producción (escritorio
      1440 y móvil 390) con assets `?v=20261231c`; commits `81690d9` y `cf96c4f`.
- [x] Revisión Goldfish adversarial (backend y Android) con subagentes de contexto
      fresco: 0 bloqueantes P0; 4 P1 + 3 P2 backend y 1 P1 + 9 P2 Android resueltos y
      documentados en `docs/egm/review-goldfish.md`.
- [x] Brief de auditoría autocontenido para sesión nueva sin contexto en
      `docs/egm/audit-brief.md` (estado real, restricciones de dispositivos, focos
      priorizados, prohibiciones y entregable esperado).
- [x] **Auditoría externa 2026-12-31 evaluada como juez y resuelta** (`docs/audits/2026-12-31/JUDGE-RESOLUTION.md`):
      33/33 hallazgos admitidos (2 P1, 12 P2, 19 P3; 0 rechazados). Correcciones en
      commits `5f85f12` (core/store/service/pool), `e4ff82b` (web/dashboard),
      `9b77b43` (worker v1.0.3) y documentación. Decisiones de producto: key terminal
      tras fallo pre-envío con aviso explícito de usar nueva key; sin failover tras
      commit; retención automática `RETENTION_DAYS=90`; tasa de verificación
      `verificados/enviados` con fila de fallidos de despacho y desglose «Por teléfono».
      Backend/web redesplegado en Railway (`SUCCESS`, `online_devices: 2`, assets
      `v=20261231d`); APK v1.0.3 compilado (no instalado: sin dispositivos ADB al
      cierre).
- [x] **Cierre post-auditoría y preparación pública (1 ene 2027):**
  - AUD-27: panel de emparejamiento dentro de `#pairing-live` con parcial
    `/partials/devices/{id}/pairing` cada 5 s, bloqueado mientras hay código/QR visible
    (`data-code-lock` + `canRefreshPairing`) y liberado al vencer.
  - AUD-30: `MarkAttemptSent` reconcilia el `sent_result_code` crudo en intentos ya
    `sent` (replay de worker viejo con 0) sin alterar estado/contabilidad.
  - Limpieza de datos de prueba: `DeleteOTPRequest` + `POST /logs/{id}/delete` con CSRF,
    confirmación y cascada; rechaza solicitudes pendientes o jobs en cola. UI «Limpieza»
    solo en registros terminales. Producción conserva sus 5 registros de prueba.
  - Retención: `RETENTION_DAYS=90` explícito en `Dockerfile`, defaults/validación testeados
    y variable fijada en Railway; `0` desactiva.
  - Móvil 390×844: navegación inferior fija de 6 accesos, tablas de Registros/Métricas en
    tarjetas etiquetadas, títulos largos con `overflow-wrap:anywhere`; 0 desbordes
    horizontales en 10 páginas (local con datos ficticios y producción); capturas en
    `docs/egm/evidence/qa-mobile/`. Flujos PRG verificados en navegador real (código de
    emparejamiento de un solo uso con bloqueo, crear app sin re-mostrar la API key al
    recargar, borrado con toast).
  - Android v1.0.4 / versionCode 5: icono adaptativo naranja a sangre sin borde blanco
    (verificado en el launcher del Redmi 8), `UrlTools` rechaza esquemas desconocidos,
    11 tests JVM (`UrlToolsTest`/`WireTest`), `lintDebug` y `assembleRelease` OK; APK
    firmado con el mismo certificado. Redmi 8 actualizado por ADB y en línea; Redmi 15
    sigue en v1.0.3 (instalar v1.0.4 cuando se conecte por USB para actualizar el icono).
  - CI `.github/workflows/ci.yml` (Go: gofmt, vet, tests, build; Android: tests, lint,
    release) verde en GitHub Actions (run `53068820654`); `gradlew` ejecutable;
    `.tmp/pool.test.exe` fuera del repo; números reales de
    `docs/egm/audit-brief.md` y este checklist sustituidos por ficticios `+53555501xx`;
    escaneo de secretos sin coincidencias. README raíz sin tocar (otro agente).
    El test de DST usa fechas históricas de 2024 (Cuba cambió a horario de verano
    permanente, por lo que una fecha futura 2026 dependía de la versión de tzdata).
  - Producción: redeploy `SUCCESS`, assets `?v=20261231e`, `/healthz` con
    `online_devices: 2`, parcial de emparejamiento y «Limpieza» verificados, retención 90
    en Railway.

## Riesgos y supuestos abiertos

- `[VERIFIED]` Códigos crudos de ETECSA: `SENT -1` y `DELIVERED -1`
  (`Activity.RESULT_OK`) tanto en Redmi 15 (Android 16) como en Redmi 8 (Android 10 /
  API 29); la clasificación actual los acepta como éxito en ambos.
- `[VERIFIED]` Arranque directo en Redmi 8 (Android 10): tras reinicio real, con
  `mDreamingLockscreen=true` y sin desbloquear, `BootReceiver` arrancó `WorkerService`
  (foreground) y `/healthz` volvió a `online_devices: 2` en ~50 s. Requiere activar
  Autostart en Seguridad (el `cmd appops set ... 10008 allow` aislado se revirtió en
  el siguiente arranque de MIUI 12.5; el toggle de Seguridad persistió).
- `[⚠️]` Redmi 15 (HyperOS/Android 16): v1.0.3 instalada y emparejada; el usuario
  confirmó que el autostart funciona con la versión nueva. La actualización del APK por
  ADB (`MY_PACKAGE_REPLACED`) sigue necesitando abrir la app manualmente tras
  `adb install -r`. La v1.0.4 (icono adaptativo sin borde blanco + `UrlTools` estricto,
  solo cambios de UI/entrada) está pendiente de instalar en el Redmi 15 cuando se conecte
  por USB; el Redmi 8 ya la tiene y el backend sigue siendo compatible.
- `[⚠️]` Redmi 8 es un equipo viejo que se reinicia solo de vez en cuando y tiene PIN
  de teléfono y PIN de SIM. Tras un reinicio espontáneo el worker puede reconectar por
  WiFi/arranque directo, pero la SIM queda PIN-locked y no podrá enviar SMS hasta
  introducir el PIN; si el teléfono está bloqueado tampoco se puede operar por ADB.
  No reiniciar ninguno de los dos equipos sin coordinarlo con el usuario (el Redmi 15
  da hotspot a la PC y el usuario duerme sin poder desbloquear el Redmi 8).
- `[⚠️]` Redmi 8: Play Store quedó deshabilitado a propósito para impedir que
  actualice GMS a la versión corrupta `26.36.35`. Para rehabilitarlo:
  `adb shell pm enable com.android.vending` (o Ajustes → Apps → Play Store → Activar)
  y desactivar la actualización automática antes de abrirlo; si GMS vuelve a fallar,
  repetir `cmd package uninstall-system-updates` o borrar datos de Play Services.
  Las actualizaciones revertidas de YouTube/Radio/Cuenta Xiaomi/Seguridad no afectan al
  worker.
- `[⚠️ UNVERIFIED]` Límite de ráfagas de SMS de Android para apps no predeterminadas y
  tope diario real de ETECSA; los límites del panel son conservadores y configurables.
- `[⏳ ACK]` Railway Free puede dormir el servicio cuando no hay workers conectados; los
  heartbeats y el ping del servidor lo mantienen despierto mientras haya un teléfono.

## Evidencia de verificación

| Comprobación | Resultado |
|---|---|
| `go test -count=1 ./...` | otp, pool, service, store y web: `ok` |
| `go vet ./...` | sin hallazgos |
| `.\gradlew.bat assembleDebug` | `BUILD SUCCESSFUL` |
| `.\gradlew.bat assembleRelease` | `BUILD SUCCESSFUL`, `app-release.apk` firmado |
| `apksigner verify` | Signer CN=OpenCuOTP Worker (release keystore local) |
| `/healthz` Railway | `{"online_devices":2,"status":"ok",...}` (Redmi 15 + Redmi 8) |
| `railway config plan` | configuración al día |
| Redmi 15 worker | Conectado por `wss://opencuotp-production.up.railway.app/ws/worker` |
| Redmi 8 worker | v1.0.1 instalado, emparejado y conectado; «Último SMS: entregado» |
| Redmi 15 worker | v1.0.2 instalada el 31 dic; conectado por `wss://`; safe area verificada |
| Autostart Redmi 15 | Reinicio real por el usuario; `BootReceiver` inició el worker con pantalla bloqueada; `/healthz` 2 en línea |
| Worker multi-versión | Redmi 15 v1.0.2 / versionCode 3; Redmi 8 v1.0.1 / versionCode 2; pairing migrado sin re-emparejar |
| Safe area Android 16 | Capturas `docs/egm/evidence/redmi15-safe-area-{before,after}.png`; IME incluido en el listener |
| Brief de auditoría | `docs/egm/audit-brief.md` |
| Auditoría 2026-12-31 | `docs/audits/2026-12-31/JUDGE-RESOLUTION.md`: 33/33 admitidos y resueltos; 3 commits de código + docs |
| Post-auditoría Go | `go test -count=1 ./...` (otp, pool, service, store, web) `ok`; `go vet ./...` limpio |
| Post-auditoría Android | v1.0.3 / versionCode 4; `assembleDebug assembleRelease` `BUILD SUCCESSFUL`; simulación JobStore/Wire `ALL ASSERTIONS PASSED` |
| Post-auditoría producción | Redeploy Railway `SUCCESS`; assets `?v=20261231d`; `/healthz` `online_devices: 2`; métricas con «Fallidos al envío» y «Por teléfono»; Ajustes muestra `5.5556` |
| Arranque directo | Redmi 8 reiniciado 09:20:33; worker online 09:21:23 con pantalla bloqueada y servicio foreground |
| Reconciliación entrega | `otp_23ae9856e32dff51d8589a4c` pasó de `sent` a `delivered` tras redeploy/replay; 3/3 entregados (100 %) |
| Persistencia tras redeploy | Workers reconectaron solos, emparejamiento conservado en volumen |
| Revisión Goldfish | `docs/egm/review-goldfish.md`: hallazgos P1/P2 corregidos con tests |
| Reinstalación APK release | 1.0.1 `Success` en Redmi 15 y Redmi 8; 1.0.2 `Success` en Redmi 15; servicio requiere abrir app o arranque directo |
| SMS real E2E | Recibido en Redmi 8; `verified` + `delivered`; 11.11 CUP / 2.00 saldo |
| Failover titular→pool | Redmi 15 pausado, envío por SIM 1 del Redmi 8, `verified` + `delivered`, 11.11 CUP / 2.00 saldo |
| E2E v1.0.1 (pool) | `v101-pool-2` entregado y verificado; 11.11 CUP / 2.00 saldo; métricas finales 3/3 entregados, 5 solicitudes / 3 verificadas, 33.33 CUP / 6.00 saldo (2 fallos 503 de prueba) |
| Reparación Redmi 8 | GMS `26.36.35` corrupto → fábrica `21.06.13`; Ajustes estable, 0 crashes |
| Aviso «sin configurar» | Desaparece tras configurar SIM 1 y SIM 2 (inactiva con número) |
| Espaciado Resumen | `#overview-live` con gap 20px/16px en producción; CSS `v=20261231c` verificado y capturas 1440/390 revisadas |
| Post-auditoría v2 Go | `go test -count=1 ./...` (config, otp, pool, service, store, web) `ok`; `go vet ./...` sin hallazgos; `gofmt` limpio |
| Post-auditoría Android v1.0.4 | `testDebugUnitTest` (11 tests), `lintDebug` y `assembleRelease` `BUILD SUCCESSFUL`; `apksigner` mismo certificado SHA-256 `6cb156e1…28c9` |
| Redmi 8 v1.0.4 | `adb install -r` `Success`; `versionCode=5 versionName=1.0.4`; `WorkerService` foreground; `/healthz` 2 en línea |
| Icono adaptativo | Launcher Redmi 8: fondo naranja a sangre, sin borde blanco |
| Retención | `RETENTION_DAYS=90` en `Dockerfile` y variable de Railway; tests de default/0/inválido en `internal/config` |
| QA móvil local | 390×844 sobre `qa.db` con datos ficticios: 10 páginas sin desbordes; PRG pairing/app/delete OK; capturas `docs/egm/evidence/qa-mobile/` |
| QA móvil producción | 390×844: login, Resumen, Métricas, Registros, Apps, Teléfonos, Ajustes, app, teléfono y log sin desbordes ni expansión de viewport |
| Producción post-auditoría | Assets `?v=20261231e`; `/healthz` `{"online_devices":2,"status":"ok"}`; `/partials/devices/1/pairing` 200 con panel; detalle de log con «Limpieza»/`/delete` |
| CI | `.github/workflows/ci.yml` en `main`; run `53068820654` verde en GitHub Actions (Go y Android: tests, lint y build) |
| Auditoría de seguridad 2027-01-01 | `docs/audits/2027-01-01/JUDGE-RESOLUTION.md`: 23/23 hallazgos admitidos y resueltos (1 P1, 9 P2, 13 P3) |
| Correcciones de seguridad | `20814ca` backend/web/cripto/rate limits; `cb7a470` Android v1.0.5; `64bbfa6` CI/Docker/cadena de suministro; `9cd12a9` evidencia/contratos |
| Historia Git sin PII | Reescrita con `git filter-repo` (sin `.tmp/pool.test.exe`, teléfonos reales → `+5355550000`); escaneo de todos los blobs: 0 teléfonos no ficticios; force-push con lease; `476c5df` → `8d8d893` |
| CI seguridad | Run `53174797789` verde: higiene, gofmt, vet, tests, `govulncheck` (0 vulns), build, `npm audit`, `docker build`, 24 tests Android, lint bloqueante, release y firma no-debug |
| Producción seguridad | Imagen no-root + `OTP_SECRET`, `TRUSTED_PROXY_HOPS=1`, `COOKIE_SECURE=true`, `RETENTION_DAYS=90`; HSTS, cookie `HttpOnly; Secure; SameSite=Lax`, `/static/` 404, flash spoofing ignorado; `/healthz` con `online_devices: 2` |
| Android v1.0.5 | Build/lint OK; APK firmado con el mismo certificado; pendiente de instalar en dispositivos (sin ADB en la sesión); BootReceiver no exportado y `dataExtractionRules` verificados en manifiesto fusionado |
| Pendiente README raíz | No se tocó por instrucción del dueño; debe actualizar `OTP_SECRET`, contraseña ≥12, `TRUSTED_PROXY_HOPS`, HSTS/backups, versión 1.0.5 y firma release sin keystore (drift en `JUDGE-RESOLUTION.md`) |

## Auditoría de seguridad 2027-01-01

- `[x]` **23/23 hallazgos admitidos y resueltos** en `docs/audits/2027-01-01/JUDGE-RESOLUTION.md`:
  SEC-01 (Go 1.26.12 + imágenes por digest + govulncheck), SEC-02 (`OTP_SECRET` externo,
  borrado de secreto legado y hashes terminales), SEC-03 (historia Git reescrita sin PII
  ni binario), SEC-04 (política de contraseña ≥12 / ≤72 bytes y sin placeholders),
  SEC-05/06/07 (IP real tras proxy confiable, límites de cuerpo/rate limits de pairing,
  API y WS, pre-chequeo de pairing), SEC-08 (contenedor no-root/su-exec), SEC-09/10 y
  SEC-17..21 (Android v1.0.5: origen de token, QR con confirmación, retención/aclarado de
  payloads, D2D excluido, BootReceiver no exportado, release sin fallback debug, lint
  bloqueante), SEC-11/12/14/15/16/22 (HMAC de pairing, `secure_delete` + checkpoint,
  permisos 0700/0600, sin listado estático, flash server-side, throttle de cambio de
  contraseña, reveal en cookie HttpOnly) y SEC-13/23 (cookie fail-closed, HSTS,
  Actions por SHA, checksum Gradle, bases por digest, Dependabot, higiene en CI).
- `[~]` **Riesgos aceptados/documentados:** token Android en SharedPreferences de
  dispositivo por requisito de direct boot (SEC-17); contraseña actual de producción no
  se fuerza a rotar (SEC-04, recomendación al dueño); sin `verification-metadata.xml` de
  Gradle/SCA Android dedicado (SEC-23, cubierto por Dependabot); README raíz pendiente de
  otro agente (drift listado en `JUDGE-RESOLUTION.md`).
- `[x]` **Producción:** desplegada imagen no-root con `OTP_SECRET` y proxy confiable;
  `/healthz` `online_devices: 2`; HSTS y cookie Secure verificados; workers
  reconectaron solos conservando el emparejamiento.

## Preparación pública (1 ene 2027)

- `[x]` **Licencia MIT** añadida (`LICENSE`, decisión del dueño) y `package.json`
  `private`/MIT; añadidos `SECURITY.md`, `CONTRIBUTING.md`, `CHANGELOG.md`,
  `.gitattributes`, plantillas de issue/PR y topics/descripción de GitHub.
- `[x]` **CI de publicación:** `go test -race`, `go mod verify`, sintaxis del
  entrypoint, build estático, `assembleDebug`+`assembleRelease`, verificación de APK
  no debuggable/no debug-signed, timeouts y `workflow_dispatch`; CodeQL (Go) y
  dependency-review activados condicionalmente cuando el repo sea público. Runs
  `53181614482` y `53182386582` verdes.
- `[x]` **Dependabot agrupado mensual** (minor/patch); cerrados los 7 PRs iniciales y
  ramas. Los PRs agrupados #8/#9 también se cerraron porque okhttp-android 5.5.1 y
  androidx.core 1.20.0 exigen compileSdk 37; migración diferida tras instalar v1.0.5.
- `[x]` **Higiene/historia:** segunda reescritura para anonimizar seriales ADB y rutas
  locales; escaneo de todos los blobs sin teléfonos no ficticios ni esos datos;
  `check_hygiene.py` ampliado; `hygiene OK: 194 tracked files checked`.
- `[x]` **Contraseña admin:** rotada por el dueño (≥12) el 1 ene 2027.
- `[ ]` **Pendientes:** README raíz (otro agente; aún desactualizado); revisar/decidir
  PR #10 de Dependabot (CI verde) después de instalar v1.0.6 en el Redmi 15; el
  Redmi 15 queda pendiente de instalar v1.0.6 por el dueño.
- `[x]` **Android v1.0.6 / compileSdk 37 (1 ene 2027):** `compileSdk = 37` con
  `minSdk = 26` y `targetSdk = 36` sin cambios, sin actualizar dependencias de
  ejecución; 24 tests JVM, lint bloqueante y release firmado OK. Instalado en Redmi 8
  (Android 10): `versionCode=7`/`versionName=1.0.6`, worker foreground y `/healthz`
  con 2 dispositivos. Redmi 15 pendiente de instalar por el dueño. CI instala
  plataformas 37.0/37.2 y build-tools 37.0.0; run `53189995001` verde.
- `[x]` **Repo PUBLIC y ajustes de seguridad aplicados (1 ene 2027):** secret
  scanning + push protection, Dependabot alerts/automated security fixes, private
  vulnerability reporting y CodeQL (Go run `53192727453` verde, 0 alertas).
  PR #10 de Dependabot (Android minor/patch) abierto y verde para revisar tras
  instalar v1.0.6 en Redmi 15.