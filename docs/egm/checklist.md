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
- [x] **Prueba de SMS real** (31 dic 2026): `POST /v1/otp/send` → HTTP 200 en 2.6 s,
      `request_id otp_05d78620120ff1731048c4a9`, destino `+5355550000` (SIM 1 del Redmi 8),
      enviado desde la SIM 1 del Redmi 15 (`+5355550000`). SMS recibido:
      `KHouse: tu codigo es 610657. Vence en 5 min.`. Recibos crudos del operador:
      `SENT -1`, `DELIVERED -1`. Código incorrecto → 400; código correcto → 200
      `verified:true`; `GET` estado → `status:"verified", send_status:"delivered"`.
      Costo registrado: 2.00 saldo / 11.11 CUP; métricas: 1 solicitud, 1 enviado,
      1 entregado, 1 verificado, 100 % entrega/verificación, 11.11 CUP de gasto.
- [x] Tarifa configurada: 2 saldo por SMS y 5.5556 CUP por saldo (2000 CUP / 360 saldo,
      180 SMS por recarga → 11.11 CUP/SMS). SIM 2 del Redmi 15 (`+5355550000`) quedó
      configurada pero inactiva por no tener saldo; suavizado el aviso de «sin configurar»
      para no marcar SIM inactivas con número.
- [x] **Redmi 8 instalado, emparejado y operativo** (31 dic 2026): dispositivo id 2
      (`bff106320606`, Redmi 8, Android 10 / API 29, release 1.0.0). Antes de instalar se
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
      4/4) configurada como `+5355550000`, activa, **Pool compartido**; SIM 2 sin SIM.
      `/healthz` reporta `online_devices: 2`.
- [x] **Failover real titular→pool** (31 dic 2026): con Redmi 15 pausado desde el panel,
      `POST /v1/otp/send` (`Idempotency-Key: real-pool-test-1`) → HTTP 200 en 3.08 s,
      `otp_d8cd1300feac9fa982a548a9`, destino `+5355550000`. El SMS salió desde la SIM 1
      del Redmi 8 (pool), se recibió en el Redmi 8:
      `KHouse: tu codigo es 215056. Vence en 5 min.`; recibo crudo `SENT -1`,
      `DELIVERED -1` también en Android 10; código incorrecto → 400; correcto → 200
      `verified:true`; estado `verified` + `delivered`; costo 2.00 saldo / 11.11 CUP
      atribuido a Redmi 8. Redmi 15 reanudado (`Pausado` desaparece) y ambos en línea.
      Métricas acumuladas: 2 solicitudes, 2 enviados, 2 entregados, 2 verificados,
      100 %, 22.22 CUP / 4.00 saldo.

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

- `[VERIFIED]` Códigos crudos de ETECSA: `SENT -1` y `DELIVERED -1`
  (`Activity.RESULT_OK`) tanto en Redmi 15 (Android 16) como en Redmi 8 (Android 10 /
  API 29); la clasificación actual los acepta como éxito en ambos.
- `[⚠️ UNVERIFIED]` Arranque del FGS tras reinicio real (`BOOT_COMPLETED`) bajo
  HyperOS/Android 16 (Redmi 15) y MIUI 12.5/Android 10 (Redmi 8). No se reinició el
  Redmi 15 para no cortar el hotspot de la PC; el Redmi 8 tampoco se reinició tras
  emparejarlo. `MY_PACKAGE_REPLACED` tras reinstalar el APK en el Redmi 15 no arrancó el
  servicio solo: hubo que abrir la app (que lo inicia al instante). Conviene probar
  `adb reboot` en el Redmi 8 y, si MIUI bloquea el autostart, habilitar «Inicio
  automático» en Seguridad.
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
| Redmi 8 worker | Instalado, emparejado y conectado; «Último SMS: entregado» |
| Persistencia tras redeploy | Worker reconectado, emparejamiento conservado en volumen |
| Revisión Goldfish | `docs/egm/review-goldfish.md`: hallazgos P1/P2 corregidos con tests |
| Reinstalación APK release | `Success`; servicio reconecta al abrir la app (health 1 en línea) |
| SMS real E2E | Recibido en Redmi 8; `verified` + `delivered`; 11.11 CUP / 2.00 saldo |
| Failover titular→pool | Redmi 15 pausado, envío por SIM 1 del Redmi 8, `verified` + `delivered`, 11.11 CUP / 2.00 saldo |
| Reparación Redmi 8 | GMS `26.36.35` corrupto → fábrica `21.06.13`; Ajustes estable, 0 crashes |
| Aviso «sin configurar» | Desaparece tras configurar SIM 1 y SIM 2 (inactiva con número) |
