# EGM Checklist — OpenCuOTP v1

> **BLUF:** Sistema completo implementado en cuatro unidades verificables: backend Go +
> SQLite, dashboard HTMX embebido, worker Android Kotlin y despliegue Railway con
> dispositivo real conectado. Queda pendiente la prueba de SMS real y el segundo equipo.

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
- [x] WebSocket OkHttp con Bearer, heartbeat, backoff con jitter, callback de red,
      recuperación de `committed` y re-sincronización de terminales.
- [x] Envío dual SIM con `SmsManager` por suscripción, `SENT`/`DELIVERED` por
      `PendingIntent` explícitos, telémetro de batería/SIM/señal.
- [x] UI: vinculación manual/QR, estado, permisos, batería/autostart, iniciar/detener,
      desvincular, actividad.
- [x] `assembleDebug` y `assembleRelease` en verde; APK release instalado en Redmi 15
      (Android 16 / API 36).
- [x] Emparejado real contra Railway desde datos móviles cubanos sin VPN; aparece
      «En línea», batería y 2 SIM Cubacel con señal 4/4.
- [x] Recuperación tras `am force-stop`: `/healthz` pasó de 0 a 1 dispositivo en línea
      al relanzar la app.
- [ ] **Prueba de SMS real** (requiere números de las SIM del Redmi 15 y un número
      destino): verificar SENT/DELIVERED, código OTP, verificación y costo/gasto.
- [ ] Instalar y emparejar el segundo equipo (Redmi 8) cuando esté conectado por USB.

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
- [x] Revisión Goldfish adversarial (backend y Android) con subagentes de contexto
      fresco: 0 bloqueantes P0; 4 P1 + 3 P2 backend y 1 P1 + 9 P2 Android resueltos y
      documentados en `docs/egm/review-goldfish.md`.

## Riesgos y supuestos abiertos

- `[⚠️ UNVERIFIED]` Códigos crudos de `SENT` y `DELIVERED` de ETECSA en los Redmi: la
  clasificación actual acepta `RESULT_OK (-1)` y `0` como éxito. Se confirmará con el
  primer SMS real y se ajustará si ETECSA devuelve otros valores.
- `[⚠️ UNVERIFIED]` Arranque del FGS tras reinicio real del Redmi 15 (`BOOT_COMPLETED`)
  bajo HyperOS/Android 16; no se reinició el equipo para no cortar el hotspot de la PC.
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
| `/healthz` Railway | `{"online_devices":1,"status":"ok",...}` |
| `railway config plan` | configuración al día |
| Redmi 15 worker | Conectado por `wss://opencuotp-production.up.railway.app/ws/worker` |
| Persistencia tras redeploy | Worker reconectado, emparejamiento conservado en volumen |
| Revisión Goldfish | `docs/egm/review-goldfish.md`: hallazgos P1/P2 corregidos con tests |
| Reinstalación APK release | `Success`; servicio reconecta al abrir la app (health 1 en línea) |
