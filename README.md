<p align="center">
  <img src="docs/cover.jpg" alt="OpenCuOTP — Central OTP privada" width="100%">
</p>

<h1 align="center">OpenCuOTP</h1>

<p align="center">
  <strong>Central OTP privada para apps propias.</strong><br/>
  Códigos por SMS a números cubanos <code>+53</code> usando teléfonos Android propios, sin pasarelas externas.
</p>

<p align="center">
  <a href="https://github.com/Rolandoepdw/open_cuotp/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Rolandoepdw/open_cuotp/actions/workflows/ci.yml/badge.svg"></a>
  <img alt="Go 1.26" src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white">
  <img alt="Android 26+" src="https://img.shields.io/badge/Android-26%2B-3DDC84?logo=android&logoColor=white">
  <img alt="License MIT" src="https://img.shields.io/badge/license-MIT-0E3B3A">
  <img alt="Railway" src="https://img.shields.io/badge/deploy-Railway-0B0D0E?logo=railway&logoColor=white">
</p>

<p align="center">
  <a href="docs/design/opencuotp-v1.md"><strong>Diseño técnico</strong></a> ·
  <a href="#api-pública"><strong>API</strong></a> ·
  <a href="SECURITY.md"><strong>Seguridad</strong></a>
</p>

> **OpenCuOTP** nace de una necesidad real: **KHouse** necesitaba verificar usuarios por SMS en Cuba sin depender de pasarelas externas. La solución convierte teléfonos Android propios en una centralita privada, con un backend Go, un dashboard HTMX y un worker Kotlin que mantiene un WebSocket persistente con el servidor.

| | |
| :--- | :--- |
| **Backend + dashboard** | Go, SQLite y HTML server-rendered con HTMX. Un solo binario. |
| **Worker Android** | Kotlin nativo, WebSocket persistente, dual SIM, cola local y recibos `SENT` / `DELIVERED`. |
| **Producción** | Railway con volumen persistente `/data`; configuración IaC en [`.railway/railway.ts`](.railway/railway.ts). |
| **Control** | Idempotencia, failover entre SIM, cuotas, cooldown, presupuestos y costos en CUP. |

## Contenido

- [Arquitectura](#arquitectura)
- [Lógica de negocio](#lógica-de-negocio)
- [API pública](#api-pública)
- [Worker Android](#worker-android)
- [Backend local](#backend-local)
- [Despliegue Railway](#despliegue-railway)
- [Tests y verificación](#tests-y-verificación)
- [Estructura](#estructura)
- [Decisiones y límites conocidos](#decisiones-y-límites-conocidos)
- [Operación diaria](#operación-diaria)
- [Contribuir y seguridad](#contribuir-y-seguridad)

## Arquitectura

```
 App cliente (KHouse)                 Admin (navegador)
        │ X-API-Key + Idempotency-Key          │ sesión + CSRF
        ▼                                      ▼
 ┌──────────────────────── OpenCuOTP (Go) ────────────────────────┐
 │  /v1/otp/send  /v1/otp/verify  /v1/otp/requests/{id}            │
 │  Dashboard HTMX: resumen, apps, teléfonos, registros, métricas, │
 │  ajustes.                                                       │
 │  OTP service ── límites, costo saldo→CUP, HMAC + AES-GCM        │
 │  Pool manager ── selección de SIM, handshake, failover         │
 │  SQLite (/data/opencuotp.db)                                    │
 └───────────────▲─────────────────────────────────────────────────┘
                 │ WSS /ws/worker (Bearer device token)
       ┌─────────┴──────────┐
       │ Redmi 15 (2 SIM)   │  ... futuros teléfonos
       │ Worker Android     │  heartbeat 15 s · SmsManager · receipts
       └────────────────────┘
```

## Lógica de negocio

1. **Enviar OTP** — `POST /v1/otp/send` valida app activa, teléfono E.164 permitido,
   `purpose` con plantilla, cooldown por destinatario, máximo diario por destinatario,
   cuota diaria por app, tope global de SMS y presupuestos en CUP. Genera un código de
   6 dígitos con `crypto/rand`, guarda su HMAC y su texto cifrado (AES-GCM) solo mientras
   está pendiente, crea un `sms_job` y lo despacha.
2. **Selección de SIM** — unidad de ruteo = SIM. Orden:
   1. SIM titular de la app.
   2. SIM del pool compartido (sin app titular).
   3. SIM titular de otra app, solo si `allow_cross_app_fallback` está activo.
   Dentro de cada nivel gana la de menor utilización `enviados_hoy / daily_limit`.
   Se exige dispositivo activo y en línea, SIM activa, presente, con número, cupo
   restante, dispositivo bajo `max_inflight` e intervalo mínimo por SIM.
3. **Handshake sin duplicados** — `job_offer` → worker persiste y responde
   `job_accept`/`job_reject` → `job_commit` → `job_started` → `SmsManager` →
   `job_sent`/`job_failed` → más tarde `job_delivered`/`job_delivery_failed`.
   Solo se reasigna **antes** de que el commit haya sido encolado (`job_offer`/`accept`
   rechazado o expirado, o `job_commit` no encolado). Una vez encolado el commit no hay
   failover: un `job_failed` posterior falla la solicitud de forma terminal y un
   timeout/desconexión queda ambiguo (`202 pending`, reserva de SIM retenida) hasta que
   llegue un `job_sent`/`job_failed` tardío o expire tras una ventana de gracia. El
   worker reconcilia por `attempt_id` al reconectar.
4. **Verificar** — `POST /v1/otp/verify` con `request_id` + código: comparación en tiempo
   constante, máximo de intentos, un solo uso, expiración y bloqueo. `verified` pertenece
   a la solicitud OTP, nunca al estado del SMS.
5. **Estados reales** — `SENT` = entregado al operador; `DELIVERED` = recibo del
   operador (puede llegar tarde o no llegar). Un envío sin recibo no se marca como
   fallido: queda «Enviado» / «sin confirmación».

### Costos en saldo y CUP

Los SMS se pagan con **saldo** y el saldo se compra con **CUP**:

- Global: **precio de un SMS en saldo** (`sms_price_saldo`, por defecto `1.00`) y
  **valor de 1 saldo en CUP** (`saldo_price_cup`, por defecto `1.00`).
- Overrides opcionales por SIM para ambos valores (útil si un plan tiene otra tarifa).
- `costo_cup = redondear(precio_sms_saldo × valor_saldo_cup, 4)`.
- Al confirmarse `SENT`, cada job guarda una **foto** de `cost_saldo` y `cost_cup`. Los
  cambios de tarifa no alteran el histórico.
- El gasto del dashboard suma esas fotos por app, SIM y teléfono (desglose «Por
  teléfono» en Métricas). El presupuesto diario reserva usando el **mayor costo efectivo
  entre las SIM elegibles** para esa app (activas, presentes, con número, cupo y ruta
  permitida); las SIM inactivas, ausentes, pausadas/revocadas o de otra app sin fallback
  no bloquean el presupuesto.

### Límites configurables desde el dashboard

| Nivel | Ajustes |
|---|---|
| Global | Interruptor de envío; prefijos permitidos; timezone; TTL OTP (60–3600 s, múltiplo de 60); dígitos (4–8); intentos (1–20); cooldown por destinatario; máximo OTP/destinatario/día; tope diario global de SMS; presupuesto diario global CUP; precio SMS en saldo; valor del saldo en CUP; fallback entre apps. |
| App | Overrides de TTL e intentos (vacío = hereda); cuota diaria de SMS (0 = sin cuota); presupuesto diario CUP (0 = sin presupuesto); plantillas por `purpose`. |
| SIM | Número; activa; límite diario de SMS; intervalo mínimo; overrides de costo (saldo y CUP); app titular (o pool). |
| Dispositivo | Nombre; máximo de envíos concurrentes; pausar/reanudar; revocar; generar nuevo emparejamiento. |

Los límites por destinatario (cooldown y máximo diario) son globales entre todas las apps.

## API pública

Encabezados: `X-API-Key` y, en `send`, `Idempotency-Key` obligatorio.

### `POST /v1/otp/send`

```bash
curl -sS -X POST https://opencuotp-production.up.railway.app/v1/otp/send \
  -H "X-API-Key: <API_KEY>" \
  -H "Idempotency-Key: login-7f3a-001" \
  -H "Content-Type: application/json" \
  -d '{"phone":"+5355551234","purpose":"login","reference":"usuario-42"}'
```

Respuestas:

- `200 {"request_id":"otp_...","status":"sent","expires_in_seconds":300}` — SMS entregado a
  la red.
- `202 {"request_id":"otp_...","status":"pending","expires_in_seconds":...}` — resultado
  ambiguo (p. ej. se perdió el socket tras el commit). Consulta
  `GET /v1/otp/requests/{id}`; no hagas otro envío con la misma key.
- `429` `cooldown` (con `retry_after_seconds`), `recipient_daily_limit`,
  `app_daily_limit`, `app_budget_exceeded`, `global_daily_limit`, `global_budget_exceeded`.
- `503 no_device` / `sending_disabled` y `502 send_failed` con `failure_code`;
  `409 idempotency_conflict`; `400` de validación (`invalid_phone`, `disallowed_prefix`,
  `unknown_purpose`, `invalid_purpose`, `invalid_idempotency_key`, `invalid_reference`).
  Si el fallo ocurrió en despacho antes de enviar SMS, el mensaje pide usar una **nueva**
  `Idempotency-Key`; ese fallo no consume cooldown ni cupo diario del destinatario.

Repetir la misma `Idempotency-Key` con el mismo `phone`+`purpose` devuelve la misma
solicitud y **nunca** envía otro SMS (el replay se evalúa antes de políticas mutables
como `allowed_prefixes`). Con otro `phone`/`purpose` responde `409`. Una key cuyo job
quedó `failed` antes de enviar es terminal: repetirla devuelve el mismo error con la
indicación de usar una nueva key; las solicitudes enviadas/entregadas se reproducen con
su `request_id`. La verificación se calcula sobre SMS enviados (`verified / sent`), no
sobre solicitudes que fallaron en despacho; el embudo muestra «Fallidos al envío» aparte.
La retención por defecto purga solicitudes terminales de más de `RETENTION_DAYS=90` días
(configurable; 0 desactiva), conservando pendientes y jobs en cola.

### `POST /v1/otp/verify`

```bash
curl -sS -X POST https://opencuotp-production.up.railway.app/v1/otp/verify \
  -H "X-API-Key: <API_KEY>" -H "Content-Type: application/json" \
  -d '{"request_id":"otp_...","code":"482910"}'
```

- `200 {"verified":true,"request_id":"otp_..."}` (idempotente si se repite).
- `400 invalid_code` + `attempts_remaining`; `429 too_many_attempts`; `410 otp_expired`;
  `409 otp_unavailable` (el SMS no llegó a enviarse); `404 request_not_found`.

### `GET /v1/otp/requests/{id}`

```json
{"request_id":"otp_...","status":"pending","send_status":"delivered","purpose":"login","verified":false,"expires_in_seconds":294}
```

`status` ∈ `pending|verified|expired|locked|failed`; `send_status` ∈
`queued|sent|delivered|failed`.

Formato de error: `{"error":"code","message":"texto", ...extras}`.

## Worker Android

APK release firmado: `android/app/build/outputs/apk/release/app-release.apk`.
Paquete: `com.opencuotp.worker` · `versionName 1.0.3` · `minSdk 26` · `targetSdk 36`.

Funcionamiento:

- Servicio en primer plano (`specialUse`) + wake lock parcial + arranque directo tras
  reinicio (`LOCKED_BOOT_COMPLETED` / `BOOT_COMPLETED`) mientras esté emparejado y
  habilitado. El pairing (SharedPreferences) y la cola (SQLite) viven en
  almacenamiento protegido por dispositivo; el pairing de versiones anteriores se migra
  automáticamente al primer desbloqueo.
- En Xiaomi es obligatorio activar **Autostart** en Seguridad → Permisos → Inicio
  automático (MIUI) o Ajustes de la app → Inicio automático en segundo plano (HyperOS);
  sin eso MIUI bloquea el broadcast de arranque aunque el APK sea `directBootAware`.
- WebSocket WSS con `Authorization: Bearer <device_token>`, heartbeat cada 15 s,
  reconexión con backoff exponencial + jitter, reacción a cambios de red y **watchdog de
  handshake de 15 s** (un TCP/TLS/upgrade colgado no deja `connecting=true` para siempre).
  Un 401/403 persistido desactiva el servicio y pide re-emparejar.
- Cola local SQLite por `attempt_id`; recupera jobs `committed` al recibir `welcome`/
  `config` (con la hora del servidor ya conocida; antes no decide expiraciones), deja los
  `sending` viejos como ambiguos (no los convierte en `job_failed`; un SENT/DELIVERED
  tardío aún los resuelve), reenvía los 500 terminales **más recientes** de las últimas
  24 h en orden cronológico en cada reconexión y poda en cada heartbeat.
- Envía con el `SmsManager` de la suscripción de la ranura indicada (`createForSubscriptionId`)
  y `PendingIntent` explícitos para `SENT` y `DELIVERED`. Clasifica éxito como
  `RESULT_OK (-1)` o `0`; guarda el código crudo de SENT aunque el recibo `DELIVERED`
  llegue primero (sin reemplazarlo por 0).
- Teléfonos: HUD de estado, vinculación por QR (`journeyapps` ZXing) o URL+código,
  checklist de permisos, solicitud de batería sin restricciones y accesos directos a
  ajustes de la app (autostart Xiaomi), botón iniciar/detener servicio, desvincular y
  registro de actividad.
- **Safe area Android 15+:** en API 35+ (donde Android fuerza edge-to-edge) la
  actividad aplica padding al `ScrollView` raíz con los insets de barras de sistema,
  display cutout e IME, y usa iconos oscuros sobre el fondo claro; en Android ≤ 14 se
  mantiene el ajuste previo del sistema. Ver `MainActivity.applyEdgeToEdgeInsets`.

### Instalar y emparejar

1. En el panel: **Teléfonos → Agregar teléfono**. Se muestra un QR y un código de un solo
   uso (vence en 15 min).
2. Instala el APK en el Android. En HyperOS/MIUI, al instalar por USB puede aparecer el
   diálogo **Install via USB**; márcalo y pulsa *Install* (o activa *Instalar vía USB*
   en Opciones de desarrollador). El APK debug permite `ws://` para LAN; el release exige
   `wss://`.
3. Abre **OpenCuOTP Worker**, pulsa **Escanear QR** (o escribe URL y código) y **Vincular**.
4. Concede SMS, Teléfono, Notificaciones y Cámara. Desactiva la optimización de batería
   y, en Xiaomi, activa **Autostart** (Inicio automático) y «Sin restricciones»; bloquea
   la app en Recientes. El Autostart de MIUI debe activarse en la pantalla de Seguridad
   (el permiso `MIUIOP(10008)` puesto solo por `cmd appops` no sobrevive al reinicio).
5. El worker se conecta y reporta las dos ranuras SIM. En el panel configura cada SIM:
   número, límite diario, intervalo, costo y app titular; actívala.
6. Verifica en el panel que el teléfono aparece **En línea** y las SIM **Detectadas**.

Si la SIM tiene PIN, tras un reinicio del teléfono el worker puede reconectar por
`LOCKED_BOOT_COMPLETED` antes del primer desbloqueo, pero no podrá enviar SMS hasta que
alguien introduzca el PIN de la SIM. Para recuperación totalmente desatendida, desactiva
el PIN de la SIM (con el riesgo físico que implica) o acepta el desbloqueo manual.

El servidor marca el dispositivo fuera de línea tras 30 s sin heartbeat (comprobado cada
2 s). `POST /api/worker/pair` es el único endpoint público del worker; el WebSocket se
autentica con el token emitido.

### Compilar

```powershell
cd android
.\gradlew.bat assembleDebug      # permite cleartext ws:// (pruebas LAN)
.\gradlew.bat assembleRelease    # firmado con android/keystore.properties si existe
```

Requisitos: JDK 17, Android SDK (compileSdk 36). Versiones: AGP 9.3.1, Kotlin 2.4.20,
Gradle 9.5.0. La firma release usa `android/keystore/opencuotp-release.jks` y
`android/keystore.properties` (ambos ignorados por Git; respáldalos).

## Backend local

```powershell
Copy-Item .env.example .env   # edita ADMIN_PASSWORD
go run ./cmd/opencuotp
```

- Dashboard: <http://localhost:8080> (usuario `admin` por defecto).
- `.env` leído por `godotenv`; variables de entorno reales tienen prioridad.
- SQLite en `DATABASE_PATH` (por defecto `./data/opencuotp.db`).
- Crear el primer admin: al arrancar sin admins, usa `ADMIN_USERNAME` (default `admin`)
  y `ADMIN_PASSWORD` (mínimo 8 caracteres). Si ya existe un admin, no se sobrescribe.
- `PUBLIC_URL` se usa para el QR y `ws_url`; `COOKIE_SECURE=true` en HTTPS.
- `RETENTION_DAYS` (por defecto `90`; `0` desactiva) purga solicitudes OTP terminales
  antiguas junto con sus jobs/intentos; nunca borra pendientes ni jobs en cola.
- `LOG_LEVEL=debug|info|warn|error`.

## Despliegue Railway

- Proyecto `opencuotp`, servicio `opencuotp`, región `us-east4-eqdc4a`, réplica 1,
  volumen `opencuotp-volume` (500 MB) montado en `/data`.
- Dominio: `https://opencuotp-production.up.railway.app`; WS:
  `wss://opencuotp-production.up.railway.app/ws/worker`.
- Variables: `ADMIN_USERNAME`, `ADMIN_PASSWORD`, `DATABASE_PATH=/data/opencuotp.db`,
  `PUBLIC_URL=https://opencuotp-production.up.railway.app`, `COOKIE_SECURE=true`.
- IaC: `.railway/railway.ts` (SDK npm `railway`, variables no gestionadas por IaC).
  `railway config plan` debe decir «up to date».
- Deploy desde la raíz: `railway up -d -y` (sube snapshot y construye el `Dockerfile`).
- Logs: `railway logs -d`. Healthcheck: `GET /healthz`.
- La cuenta está en plan Trial/Free; al terminar el trial hay que bajar explícitamente a
  Free para no quedar con deployments detenidos.

Volumen y backups: SQLite vive en `/data/opencuotp.db`. Para respaldar, copia el archivo
con la app detenida o usa `railway volume files`/SSH; el volumen Free está incluido.
El servidor hace checkpoint WAL al cerrar ordenadamente (SIGTERM).

## Tests y verificación

```powershell
go test -count=1 ./...
go vet ./...
cd android; .\gradlew.bat assembleDebug assembleRelease
```

Cobertura Go: `internal/otp` (códigos, HMAC, AES-GCM, teléfonos, plantillas GSM-7,
tokens), `internal/store` (migraciones, settings, admin/sesiones, apps/API keys,
plantillas, emparejamiento, telemetría, SIMs/titular, ciclo OTP/job/intentos, expiración,
agregados), `internal/service` (envío, idempotencia, límites, presupuestos, overrides,
verificación, estados), `internal/pool` (WebSocket real simulado: happy path, fallback,
timeout de aceptación, ambiguo tras commit, desconexión, selección por niveles/uso,
telemetría, offline) y `web` (login/CSRF, dashboard completo, pairing, API E2E con worker
WebSocket, costos 1.5 saldo × 200 CUP = 300 CUP, CSV, pausa/reanudación, rate limit).

## Estructura

```
cmd/opencuotp/          binario principal y apagado ordenado
internal/config/        carga de entorno
internal/otp/           primitivas puras: OTP, HMAC, cifrado, teléfono, plantillas GSM-7
internal/store/         SQLite, migraciones, consultas y transacciones
internal/service/       reglas de negocio de envío/verificación
internal/pool/          hub WebSocket, protocolo worker, selección y failover
web/                    HTTP API + dashboard embebido + tests E2E
  templates/, static/   UI HTMX/CSS/JS/fuentes locales
android/                worker Kotlin + Gradle + recursos
.railway/railway.ts     infraestructura Railway
docs/design/            documento de diseño v1
docs/egm/               checklist, contratos y revisión EGM
```

## Decisiones y límites conocidos

- Un solo administrador; no hay registro público ni multi-tenant.
- SQLite con una conexión de escritura (suficiente para volumen personal).
- El worker no es app de SMS predeterminada; Android puede limitar ráfagas de SMS de
  apps no predeterminadas. Usa `daily_limit` conservadores y varios teléfonos.
- Los recibos `DELIVERED` dependen del operador; pueden faltar o llegar tarde.
- El fallback cambia el número remitente durante la contingencia; el SMS incluye el
  nombre de la app.
- Railway Free duerme el servicio sin tráfico saliente; los heartbeats del worker y sus
  respuestas lo mantienen despierto mientras haya un teléfono conectado.
- Android 14+ exige `POST_NOTIFICATIONS` para ver la notificación persistente; el
  servicio funciona aunque se niegue, pero se recomienda concederlo.

## Operación diaria

1. Revisa **Resumen**: teléfonos en línea, SIM listas, fallos y gasto del día.
2. **Teléfonos**: mantén las SIM activas, con número correcto y límite diario acorde a
   tu plan; pausa o revoca equipos sospechosos.
3. **Apps**: crea una app por servicio, guarda su API key, define plantillas por
   `purpose` y cuotas/presupuestos.
4. **Registros**: investiga un envío concreto (intentos, códigos crudos del operador,
   costo). **Métricas**: exporta CSV por rango para estimar gasto real.
5. **Ajustes**: sube o baja cooldowns, cuotas y topes según demanda y disponibilidad de
   teléfonos; el interruptor global corta todo en emergencias.

## Contribuir y seguridad

- [Guía para contribuir](CONTRIBUTING.md)
- [Política de seguridad](SECURITY.md)
- [Licencia MIT](LICENSE)
