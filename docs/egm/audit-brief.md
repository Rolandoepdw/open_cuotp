# Brief de auditoría — OpenCuOTP v1 (sesión nueva, sin contexto)

> **Para quién:** auditor con contexto cero que abre este repo por primera vez.
> **Objetivo:** revisar de forma adversarial el sistema en producción y el código,
> encontrar fallos reales (no teóricos) y documentarlos con evidencia reproducible.
> **Fecha de referencia:** 31 dic 2026. **Commit de código base:** `77c6e79`
> (worker v1.0.2 con safe area Android 15+); ver `git log --oneline -10` para los
> commits de documentación posteriores.
> **Regla de oro:** no romper los teléfonos ni gastar saldo/SMS reales sin aprobación
> explícita del dueño. Ver «Prohibiciones» al final.

## 1. Qué es OpenCuOTP

Central privada de OTP por SMS para Cuba (`+535...`). Un backend Go + SQLite recibe
`POST /v1/otp/send`, genera un código de 6 dígitos y lo despacha por WebSocket a
teléfonos Android emparejados que envían el SMS con `SmsManager` (dual SIM) y reportan
`SENT`/`DELIVERED`. El cliente verifica con `POST /v1/otp/verify`.

- **Backend:** Go 1.26.3 (`cmd/opencuotp`, `internal/{config,otp,store,service,pool}`,
  `web` con plantillas HTMX embebidas + CSS/JS propios).
- **Base de datos:** SQLite (`DATABASE_PATH=/data/opencuotp.db`, volumen Railway).
- **Worker Android:** Kotlin nativo, `com.opencuotp.worker`, `minSdk 26`, `targetSdk 36`,
  release firmado, sin Play Services. Código en `android/app/src/main/java/...`.
- **Deploy:** Railway Free, proyecto/servicio `opencuotp`, región `us-east4-eqdc4a`,
  réplica 1, volumen `opencuotp-volume` 500 MB en `/data`, IaC `.railway/railway.ts`.
- **Producción:** <https://opencuotp-production.up.railway.app> ·
  dashboard `/login` (usuario `admin`, contraseña en `.env` → `ADMIN_PASSWORD`) ·
  health público `GET /healthz`.
- **API pública:** `X-API-Key`, `Idempotency-Key` obligatoria:
  - `POST /v1/otp/send` `{phone, purpose, reference?}` → 200 `{request_id,status:"sent"}`
    o 202 `pending`; errores 400/401/409/429/502/503.
  - `POST /v1/otp/verify` `{request_id, code}`.
  - `GET /v1/otp/requests/{id}` → `status` (`pending|verified|expired|locked|failed`) y
    `send_status` (`queued|sent|delivered|failed`).
- **Worker gateway:** `POST /api/worker/pair` (código de un solo uso) y
  `GET /ws/worker` (Bearer `device_token`, JSON: `hello`, `config`, `job_offer`,
  `job_accept/reject`, `job_commit`, `job_started`, `job_sent`, `job_failed`,
  `job_delivered`, `job_delivery_failed`, `heartbeat`/`heartbeat_ack`).
- **Documentación existente (leer en este orden):**
  `README.md`, `docs/design/opencuotp-v1.md`, `docs/egm/checklist.md`,
  `docs/egm/review-goldfish.md` (revisión inicial + addendum con hallazgos de campo),
  `android/README.md`, `internal/*/README.md`, `web/README.md`.

## 2. Estado real de producción (31 dic 2026)

- **App KHouse** (id 1), plantilla `login`: `KHouse: tu codigo es {code}. Vence en {minutes} min.`
  (1 segmento GSM-7). API key de KHouse en `.tmp/railway-info.json` (ignorado por Git;
  contiene secreto). **No imprimir secretos en logs/respuestas.**
- **Costos:** 2 saldo por SMS; 5.5556 CUP por saldo (2000 CUP / 360 saldo; 180 SMS por
  recarga) → **11.11 CUP por SMS**. Sin overrides por SIM actualmente.
- **Límites:** TTL 300 s, 6 dígitos, máx. 5 intentos, cooldown 60 s, máx. 10 OTP por
  destinatario/día, `allow_cross_app_fallback` activo, cuotas/presupuestos por app y
  globales en 0 (sin límite). Límite diario por SIM: 30; intervalo mínimo 2 s.
- **Dispositivos (ambos en línea; `/healthz` → `online_devices: 2`):**
  - **id 1 — Redmi 15** (`<redmi15-adb>`, `25062RN2DA`, Android 16 / API 36, HyperOS,
    app v1.0.2 instalada por última vez el 31 dic). **Da hotspot a la PC y a la red
    del entorno de auditoría.** SIM 1 `+5355550101`: activa, titular de KHouse, con
    saldo. SIM 2 `+5355550102`: configurada en pool compartido pero **inactiva** (sin
    saldo). Autostart de HyperOS («Background autostart») activado; el worker arrancó
    solo tras reinicio real del teléfono (ver §3).
  - **id 2 — Redmi 8** (`<redmi8-adb>`, Android 10 / API 29, MIUI 12.5, app v1.0.1;
    la v1.0.2 solo cambia la UI edge-to-edge de Android 15+, no afecta a Android 10).
    **Equipo viejo que se reinicia solo de vez en cuando; tiene PIN de teléfono y PIN
    de SIM.** SIM 1 `+5355550103`: activa como **Pool compartido**, con saldo; SIM 2
    sin SIM. Autostart de MIUI activado en Seguridad → Inicio automático. El teléfono
    puede no estar conectado por USB (normalmente solo el Redmi 15 lo está).
    Play Store **deshabilitado a propósito** en este equipo (ver §4).
- **Métricas actuales del panel:** 5 solicitudes OTP, 3 verificadas (60 %), 3 SMS
  enviados, 3 entregados (100 % de entrega), 33.33 CUP / 6.00 saldo. Las 2 solicitudes
  no verificadas son pruebas controladas que devolvieron `503 no_device` (`v101-locked`,
  `v101-locked-2`) mientras el Redmi 8 estaba momentáneamente fuera de línea; quedaron
  persistidas como fallidas. **No hay UI para borrar datos de prueba.**

## 3. Evidencia ya verificada (no re-verificar salvo para reproducir)

- `go test -count=1 ./...` y `go vet ./...` en verde antes de v1.0.2; la v1.0.2 solo
  tocó UI Android (`assembleDebug` y `assembleRelease` → `BUILD SUCCESSFUL`).
- **SMS reales E2E** (cada uno cuesta 2 saldo / 11.11 CUP; no repetir sin permiso):
  1. Titular Redmi 15 → `+5355550103`: `otp_05d78620120ff1731048c4a9`, `verified`,
     `delivered`, crudos `SENT -1`, `DELIVERED -1`.
  2. Failover real (Redmi 15 pausado en panel) → SIM 1 Redmi 8:
     `otp_d8cd1300feac9fa982a548a9`, destino `+5355550103`, `verified`, `delivered`,
     crudos `-1/-1`, costo 2.00 saldo / 11.11 CUP. Redmi 15 reanudado.
  3. v1.0.1, pool Redmi 8: `otp_23ae9856e32dff51d8589a4c` (`v101-pool-2`), destino
     `+5355550101`, `verified`, `delivered`. Durante esta prueba el `DELIVERED -1`
     llegó antes que el `SENT`; se corrigió el backend (`reconcileStoredDelivery` en
     `internal/pool/manager.go`) y tras redeploy el replay dejó el job en `delivered`.
- **Arranque directo / autostart:**
  - Redmi 8 (Android 10): reinicio real; con `mDreamingLockscreen=true` (sin
    desbloquear) `BootReceiver` arrancó `WorkerService` y `/healthz` volvió a 2.
    Requiere el toggle real de Autostart en Seguridad; `cmd appops set ... 10008
    allow` aislado no sobrevivió al reinicio en MIUI 12.5.
  - Redmi 15 (Android 16/HyperOS): reinicio real por el usuario; el worker arrancó
    automáticamente antes del primer desbloqueo (`Start proc ... for broadcast
    BootReceiver`, `isForeground=true`, appops `MIUIOP(10008): allow`), y `/healthz`
    volvió a `online_devices: 2`. Evidencia en `docs/egm/checklist.md`.
- **Safe area Android 15+:** la app dibujaba bajo barra de estado/navegación en el
  Redmi 15 (API 36). v1.0.2 aplica padding por `WindowInsetsCompat` (systemBars +
  displayCutout + IME) solo en API ≥ 35; en Android 10 se mantiene el comportamiento
  previo. Capturas antes/después en
  `docs/egm/evidence/redmi15-safe-area-before.png` y `...-after.png`.

## 4. Restricciones y riesgos del entorno físico

- **Redmi 15 = hotspot de la PC.** No reiniciarlo, no apagar datos móviles/WiFi, no
  desactivar el hotspot ni quitar la SIM 1 sin coordinar: se pierde internet del
  entorno y de la sesión. El hotspot lo da el propio teléfono aunque el worker esté
  detenido; el worker se puede abrir/detener desde la app.
- **Redmi 8 = equipo viejo e inestable.** Se reinicia solo; tiene PIN de teléfono y PIN
  de SIM. Tras un reinicio espontáneo el worker puede reconectar por arranque directo,
  pero **no puede enviar SMS hasta que alguien introduzca el PIN de la SIM** (y si está
  bloqueado tampoco se puede operar por ADB). No reiniciar ni asumir que se puede
  desbloquear sin el usuario. El usuario suele dormir con el teléfono bloqueado.
- **Play Store deshabilitado en Redmi 8.** El 31 dic una actualización corrupta de
  Google Play Services (`26.36.35`, `Bad checksum` en dex) hacía cerrar Ajustes,
  Archivos y Seguridad a los 1–3 s. Se ejecutó `cmd package uninstall-system-updates`
  (MIUI revirtió también actualizaciones de otras apps del sistema: Play Store,
  YouTube, Radio, Cuenta Xiaomi, Seguridad; **sin borrar datos**) y GMS volvió a fábrica
  `21.06.13`. Play Store se dejó en `disabled-user` para evitar que reinyecte GMS roto.
  Si se reactiva: `adb shell pm enable com.android.vending` y desactivar auto-update
  antes de abrirlo. **No repetir `uninstall-system-updates` a ciegas**: en MIUI 12.5
  revirtió actualizaciones de muchos paquetes del sistema además del pedido.
- **ADB:** en el Redmi 15 está activa la depuración USB; la inyección de taps/keyevents
  no está disponible en HyperOS (no abre teclado con `input tap`), así que el teclado/
  IME de la UI no se pudo probar en dispositivo real. En el Redmi 8 sí se habilitó
  «Depuración USB (Ajustes de seguridad)» e `input` funcionó mientras estuvo desbloqueado.
- **Secretos:** `.env` (ADMIN_PASSWORD, etc.), `.tmp/railway-info.json` (API key de
  KHouse) y `android/keystore/*` están ignorados por Git. No pegar su contenido en
  chats, issues, logs de auditoría ni commits. El keystore release es necesario para
  futuras actualizaciones de la app; respaldarlo fuera del repo.

## 5. Cómo trabajar con el repo

- Flujo ub-mode/EGM: cambios pequeños y verificables, test antes del fix cuando sea
  posible, `gofmt -w`, `go vet ./...`, `go test -count=1 ./...`; commits pequeños con
  motivo + prueba, push a `main`.
- Windows + PowerShell; si Defender bloquea el cleanup de `go test`, compilar el test
  con `go test -c -o .tmp\x.test.exe ./paquete` y ejecutarlo.
- Android:
  ```powershell
  cd android
  .\gradlew.bat assembleDebug assembleRelease --console=plain
  ```
  APK release: `android/app/build/outputs/apk/release/app-release.apk`.
  Instalación con confirmación MIUI/HyperOS: existe un helper local ignorado
  `.tmp/install-apk.ps1 -Dev <serial>` que ejecuta `adb install -r` y pulsa
  «Remember my choice»/«Install» por `uiautomator`; si no está, instalar manualmente
  vigilando el diálogo del teléfono (`adb -s <serial> install -r <apk>`).
  En Redmi 8 suele hacer falta que el teléfono esté desbloqueado para instalar.
- Producción:
  ```powershell
  Invoke-WebRequest https://opencuotp-production.up.railway.app/healthz -UseBasicParsing
  railway logs -d
  railway up -d -y          # redeploy desde el directorio del repo
  railway deployment list --json
  railway config plan       # IaC .railway/railway.ts
  ```
  El login admin requiere `ADMIN_PASSWORD` de `.env`; formularios admin exigen `_csrf`
  (meta `csrf-token` en el HTML).
- Chequeos de dispositivos (solo lectura): `adb devices -l`,
  `adb -s <serial> shell pidof com.opencuotp.worker`,
  `adb -s <serial> shell dumpsys activity services com.opencuotp.worker | Select-String isForeground`,
  `adb -s <serial> shell cmd appops get com.opencuotp.worker | Select-String 10008`,
  `adb -s <serial> shell dumpsys activity services ...`.
- Tests web E2E: `web/web_test.go`; pool: `internal/pool/pool_test.go`; service:
  `internal/service/service_test.go`; store: `internal/store/store_test.go`.
  No hay tests instrumentados de Android ni CI configurado.

## 6. Focos de auditoría priorizados (con preguntas concretas)

### A. Worker Android: ciclo de vida y fiabilidad (máxima prioridad)

Archivos: `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt`,
`.../data/JobStore.kt`, `.../data/Prefs.kt`, `.../sms/*`, `AndroidManifest.xml`,
`MainActivity.kt`.

- ¿El FGS `specialUse` + wake lock sobrevive horas en HyperOS/MIUI con pantalla
  apagada, Doze, ahorro de batería y hotspot activo? (El 31 dic se aclaró que el
  servicio que apareció apagado había sido detenido manualmente por el usuario; aun
  así, validar longevidad y qué pasa si MIUI mata el proceso.)
- ¿Qué ocurre si el socket muere en silencio (sin `onFailure`) o si la red cambia
  (WiFi↔datos) mientras la pantalla está bloqueada? Revisar backoff, `connecting`,
  `networkCallback`, ping de OkHttp y possibility de quedar en `connected=true`
  colgado. En una prueba se vio una desconexión que no reconectó hasta abrir la app
  (coincidió con actividad del usuario; investigar si es reproducible).
- Arranque directo: `Prefs` y `JobStore` en almacenamiento protegido por dispositivo;
  migración CE→DP; ¿qué pasa si la app se actualiza con jobs pendientes? (la BD local
  vieja en CE se abandona; el servidor debería recuperar el estado por timeout/replay).
  ¿`locked boot` + SIM PIN? ¿`BootReceiver`/`SmsStatusReceiver` `directBootAware`
  funcionan antes del primer unlock? ¿`NotificationManager`/PendingIntent/OkHttp
  funcionan pre-unlock? ¿Replay de terminales (500 máx., 24 h) suficiente?
- Semántica de `sending`/`committed`: ventana de crash entre `markSending`, llamada a
  `SmsManager` y recepción de `SENT`/`DELIVERED`; `sweepStaleSending` a 120 s;
  `pendingIntent` explícitos; reintentos; doble envío.
- Entrega antes de `SENT` en el worker: `markDeliveryFailed` acepta `sending`/`sent`,
  `Wire.jobEvents` emite prefijo `job_sent`; ¿hay otros órdenes posibles?
- `AuthRejected` (401/403) desactiva worker; ¿qué pasa con token revocado y
  re-emparejamiento? ¿Es aceptable la diferencia de versión 1.0.2 en Redmi 15 vs
  1.0.1 en Redmi 8 (solo UI safe area)?
- Seguridad local: `Prefs` guarda `device_token` en almacenamiento protegido por
  dispositivo (disponible pre-unlock); valorar si es aceptable para el modelo de
  amenaza. Backup Android desactivado (`allowBackup=false`).

### B. Protocolo, concurrencia e idempotencia del backend

Archivos: `internal/pool/manager.go` (+ tests), `internal/service/service.go`,
`internal/store/*`, `web/worker.go`, `web/api.go`.

- Repasar la máquina de estados del job (`queued → sent → delivered|failed delivery`;
  `queued → failed dispatch`) y de la solicitud OTP. Buscar carreras entre
  `applyDelivery`, `markSent`, `handleUnrouted`, `drainBufferedEvents`, expiración,
  timeouts de `resultTimeout` y desconexiones.
- **Idempotencia:** misma `Idempotency-Key` con mismo payload devuelve replay; con
  payload distinto 409. Si la primera llamada terminó en `503 no_device` o
  `sending_disabled`, el request fallido queda persistido y **la misma key sigue
  devolviendo 503 para siempre**; decidir si es correcto o si debería liberar la key
  (hoy el mensaje de error no dice «usa nueva key» para 503, sí para 502). También
  revisar concurrencia de dos `send` con la misma key.
- Límites: reserva bajo `sendMu` de cuota/presupuesto con `UsageInRange` (enviados +
  `queued` en el día) y `MaxEffectiveSMSCost`; verificar con presupuestos, overrides
  por SIM, cambio de día/zona horaria (`America/Havana`), DST y jobs en vuelo.
  ¿`queued` fallidos por dispatch siguen contando en la reserva? ¿Cooldown por
  destinatario y límite por destinatario/día son atómicos frente a concurrencia?
- Failover: titular→pool→otras apps (esta última requiere `allow_cross_app_fallback`);
  no duplicar SMS si un intento quedó ambiguo; reintentos excluyen la SIM fallida;
  costo/`is_fallback`; `MaxAttempts`. No hay prueba real con dos apps (solo una app
  KHouse); sí tests unitarios/E2E web.
- Entrega: `reconcileStoredDelivery` nuevo; probar `DELIVERED -1/0` y códigos
  desconocidos antes/después de `SENT`; `MarkJobDeliveryFailed` conserva `sent_at` y
  costo; ¿métrica de entregados cuenta jobs fallidos de entrega correctamente?
- Fechas/expiración: `ExpireStale` y `otp_requests` vencidas; limpieza de códigos
  cifrados; mientras `pending` el cifrado AES-GCM existe; al `sent` se limpia.

### C. Datos, persistencia y retención

- Esquema SQLite (`internal/store/schema.go` o migraciones): revisar índices,
  constraints, WAL, busy timeouts, transacciones, idempotencia de inserts.
- **Retención:** no hay job de purga visible de `otp_requests`, `sms_jobs`,
  `sms_attempts`, sesiones o logs de intentos; estimar crecimiento y definir política.
- Backups/restore del volumen Railway (`/data/opencuotp.db`): no hay backup automático
  documentado; probar copia con `sqlite3 .backup` o similar y restauración en local.
- Privacidad/PII: teléfonos, referencias, contenido renderizado plantilla, `code_hash`
  HMAC, `code_ciphertext` AES-GCM, `request_hash`, claves secretas de app solo hash;
  revisar qué se muestra en logs y dashboard, y expectativas de retención.
- Secretos: el secreto OTP (`otp_secret`) se genera y persiste en SQLite
  (`app_secrets`), no en variables de entorno; rotarlo/borrarlo invalida OTP pendientes
  (aceptable). Comprobar que no se loguea junto con API keys/tokens/contraseñas.

### D. Seguridad web/API y cadena de suministro

- Login admin: cookie HttpOnly/Secure/SameSite, `COOKIE_SECURE=true`, CSRF en todos
  los POST admin, rate limit atómico (`loginLimiter.reserve`, sin confiar en
  `X-Forwarded-For`), sesión expira, logout, cambio de contraseña.
- API: comparación de API key hash, límites de tasa por app/API key/IP (¿existe
  rate limit de `/v1/otp/send` más allá de cooldown por destinatario?), validación de
  JSON estricta (`decodeJSON` exige EOF), cabeceras de seguridad/CSP, XSS en
  plantillas HTMX (escapes), redirecciones, open redirect.
- Worker gateway: pairing de un solo uso atómico y expiración, rate limit de pairing,
  token de dispositivo solo hash en DB, autenticación WS, mensajes malformados,
  límites de tamaño, `Origin` (no aplica a worker), path del WS.
- Dependencias: `go list -m all`, `npm audit` (SDK Railway), Gradle dependencies;
  revisar versiones vulnerables o sin mantenimiento. No hay CI; proponer al menos
  `go test`/`go vet`/`assembleRelease` automatizados.
- Revisar historial Git por secretos filtrados (`git log -p` selectivo; `.env` y
  keystore están ignorados; verificar que nunca se commitearon).

### E. Frontend/UX (dashboard + app Android)

- **App Android v1.0.2:** el fix de edge-to-edge se verificó visualmente en Redmi 15
  (capturas en `docs/egm/evidence/`); no se pudo probar el IME en dispositivo real
  (input injection deshabilitado en HyperOS). Revisar: padding con teclado abierto,
  rotación (la activity es portrait), tamaños de fuente/zoom, contraste, lectores de
  pantalla, estados de error, y comportamiento en Android 10 (no debe cambiar).
- **Dashboard HTMX:** revisar con datos reales (5 solicitudes, 2 fallidas de prueba),
  métricas (fórmula de tasa de verificación incluye solicitudes fallidas; ¿es la
  deseada?), paginación/filtros, CSV, accesibilidad, foco, responsive móvil, estados
  vacíos, validaciones de formularios (costos, límites, E.164), y que los textos
  reflejen el comportamiento real (p. ej. 503/idempotencia).
- Revisar que el coste por SMS en panel/config se calcule bien con decimales
  (2 saldo × 5.5556 CUP = 11.11 CUP), overrides por SIM y snapshots por envío.

### F. Operación y despliegue

- Railway Free: 1 réplica + SQLite es correcto mientras no se escale; `healthcheck
  /healthz`; volumen 500 MB; qué pasa si el servicio duerme (sin workers) y cómo se
  despierta; límites de uso/costos.
- Observabilidad: solo logs estructurados; no hay métricas/alerts externos. Definir
  señales mínimas (worker offline > N min, tasa de fallos, presupuesto).
- Runbook: re-emparejar dispositivo, revocar token, recuperar GMS/Play Store en Redmi 8,
  cambiar contraseña admin, rotar API key de app (no hay UI aparente para rotar API
  key; verificar), backup/restore de DB, qué hacer si el Redmi 15 (hotspot) se apaga.
- Escalabilidad: hasta 5–10 apps futuras y más teléfonos; revisar límites de pool,
  sesiones, `sendMu` global (serializa validaciones; ver si es cuello de botella
  aceptable), tamaño de SQLite.

## 7. Prohibiciones para la sesión de auditoría

1. **No reiniciar el Redmi 15** (corta hotspot/internet) ni el Redmi 8 sin
   coordinarlo: el Redmi 8 es viejo, se reinicia solo y requiere PIN de SIM/teléfono.
2. **No desactivar hotspot, datos, WiFi ni la SIM 1 del Redmi 15.**
3. **No habilitar Play Store en Redmi 8** sin desactivar antes la actualización
   automática; no repetir `uninstall-system-updates` a ciegas.
4. **No enviar SMS reales** (cada envío cuesta 2 saldo / 11.11 CUP) ni crear apps/
   tokens/revocar dispositivos en producción sin aprobación explícita. Para pruebas
   de envío, preferir entorno local (`go test`, `web` httptest, DB temporal).
5. **No imprimir ni commitear** `.env`, API keys, tokens, keystore ni contraseñas.
6. **No modificar la DB de producción** a mano ni borrar el volumen; si se propone
   limpieza de datos de prueba, que sea con backup y aprobación.
7. Si se encuentra un bug y se va a corregir: tests primero/después, `go test -count=1
   ./...`, `go vet ./...`, build Android si aplica, commits pequeños con evidencia y
   push a `main`; si la sesión es solo auditoría, entregar informe sin tocar código.

## 8. Entregable esperado de la auditoría

Para cada hallazgo:

- **ID / severidad** (P0 bloqueante, P1 grave, P2 moderado, P3 menor) y si es
  **verificado** (reproducido con evidencia) o **sospecha fundamentada**.
- Archivo:línea, explicación del impacto real, pasos/ comandos de reproducción,
  evidencia (salida, test, captura) y corrección propuesta o aplicada.
- Distinguir problemas de código vs. limitaciones del entorno (SIM PIN, Redmi 8 viejo,
  hotspot, Play Store deshabilitado).
- Resumen final: qué se arregló, qué queda abierto, y actualización de
  `docs/egm/checklist.md` / `docs/egm/review-goldfish.md` si corresponde.

## 9. Commits recientes de referencia

```
77c6e79 worker: respect Android 15+ edge-to-edge safe area (v1.0.2)
3fb0123 pool: reconcile delivery receipts that arrive before SENT confirmation
9beb455 worker: direct-boot support so the service starts after reboot before unlock (v1.0.1)
7a06086 docs: v1.0.1 direct boot, MIUI autostart and delivery reconciliation findings
7308124 docs: record Redmi 8 setup, GMS repair and pool failover E2E
```
