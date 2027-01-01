# android — contrato (EGM)

Worker nativo Kotlin (`com.opencuotp.worker`), `minSdk 26`, `compileSdk 37`,
`targetSdk 36`, sin Google Play Services. APK debug permiten `ws://`; release exige
`wss://`. Versión actual `1.0.6` (`versionCode 7`).

## Interface

- `ui.MainActivity` — vinculación por QR (`ScanContract`) o URL+código, estado del
  servicio, permisos, batería, iniciar/detener, desvincular, actividad.
  `applyEdgeToEdgeInsets` (API 35+) aplica al `ScrollView` raíz (`@id/root`) los insets
  de `systemBars | displayCutout` e `ime`, y fija iconos oscuros en las barras de
  sistema (`isAppearanceLightStatusBars/NavigationBars = true`); en API < 35 no altera el
  ajuste del sistema. Un QR escaneado solo rellena URL/código y muestra un diálogo de
  confirmación con el origen normalizado, el código y el aviso de control de SMS; el
  emparejamiento no se envía hasta pulsar «Emparejar». El `ws_url` devuelto por el
  servidor se valida contra el origen/esquema/ruta de la URL base (`UrlTools`); si no
  coincide no se guarda token ni se inicia el servicio. Mientras está emparejado,
  «Guardar URL» solo acepta el mismo origen (esquema/host/puerto); cambiar de servidor
  exige desvincular y emparejar de nuevo. Al desvincular y antes de guardar un nuevo
  emparejamiento se detiene el servicio y se borra `JobStore` completo.
- `service.WorkerService` — foreground service `specialUse`, `directBootAware`, wake lock
  parcial, OkHttp WebSocket con `Authorization: Bearer`, heartbeat 15 s, backoff 1.5→30 s
  con jitter, callback de red, watchdog de handshake de 15 s (solo durante la conexión;
  no afecta al socket ya abierto) y generaciones de intento para ignorar callbacks de
  sockets viejos. Recupera jobs `committed` solo después de `welcome`/`config` (con
  `server_time` conocido) en cada reconexión. Un 401/403 persiste `authRejected` y
  detiene el servicio sin bucle de reintentos. La notificación refleja «Conectado y
  escuchando» si ya estaba conectado. Antes de construir el WebSocket valida que
  `wsUrl` guardado coincida con el origen/esquema/ruta de `serverUrl`; si no coincide,
  registra un error genérico y se detiene sin enviar el Bearer token.
- `service.BootReceiver` — `LOCKED_BOOT_COMPLETED`, `BOOT_COMPLETED`,
  `QUICKBOOT_POWERON` y `MY_PACKAGE_REPLACED` → `WorkerService.ensureRunning` si está
  emparejado y habilitado. `directBootAware`; `android:exported="false"` (solo recibe
  broadcasts del sistema/acciones explícitas del propio paquete).
- `sms.SmsSender` — `SmsManager.createForSubscriptionId(subId)` / getter API<31 según
  `slot`; PendingIntent explícitos a `SmsStatusReceiver`.
- `sms.SmsStatusReceiver` — `directBootAware`; acciones `com.opencuotp.worker.SMS_SENT` y
  `SMS_DELIVERED`.
- `sms.DeviceTelemetry` — batería/carga y estado de las dos ranuras SIM (operador,
  presencia, señal 0–4).
- `data.Prefs` — SharedPreferences en almacenamiento **protegido por dispositivo**;
  migra una sola vez el pairing desde almacenamiento cifrado por credencial cuando el
  usuario desbloquea tras actualizar. Guarda `authRejected` (persistido en 401/403;
  `ensureRunning` no arranca si está activo; se limpia al re-emparejar/desvincular/cambiar
  URL). El token nunca se registra en logs.
- `data.JobStore` — SQLite en almacenamiento **protegido por dispositivo** (`attempt_id`
  PK) con estados `accepted → committed → sending (posiblemente ambiguo) → sent →
  delivered | failed`. `markSent`/`markSendFailed` registran `sent_code` aunque ya exista
  recibo de entrega; al pasar a estado terminal (`sent`, `delivered`, `failed`) se borran
  `phone` y `body` (solo quedan IDs/estado/códigos/error/timestamps para replay).
  `listReplayable` toma los 500 terminales más recientes y los devuelve en orden
  cronológico; `touchSending` refresca `updated_at` sin cerrar filas ambiguas.
  `PRAGMA secure_delete=ON`; `clearAll()` borra todas las filas y hace checkpoint del WAL;
  en el primer uso desde la versión actual elimina la DB antigua en almacenamiento
  cifrado por credencial (`worker_jobs.db` + `-wal`/`-shm`/`-journal` de ≤ v1.0.0).
- `net.Wire` — JSON de protocolo; `jobEvents` reconstruye el prefijo idempotente.
- `net.UrlTools` — normaliza la URL base (minúsculas, `ws/wss`→`http/https`, `https://`
  por defecto, sin barra final) y rechaza esquemas distintos de `http/https/ws/wss`.
  Añade validación pura de `ws_url` (`isValidPairingWsUrl`: mismo host/puerto efectivo,
  `https→wss`/`http→ws`, ruta exacta `/ws/worker`, sin credenciales/query/fragment),
  `isValidBaseUrl`, `origin` (canónico, sin puerto por defecto) y `sameOrigin`.
- `net.QrPayload` — parser JVM puro de QR (`{url, code}` o URL con `?code=`), sin
  dependencias Android.
- Manifest — `allowBackup=false`, `fullBackupContent=false` y
  `dataExtractionRules="@xml/data_extraction_rules"` excluyendo todos los dominios de
  backup en nube y transferencia dispositivo-a-dispositivo (`root`, `file`, `database`,
  `sharedpref`, `external` y `device_*`).
- Build — `assembleRelease` solo firma con `signingConfig` release cuando existe
  `android/keystore.properties`; si falta, produce un APK release sin firmar (nunca cae a
  la clave debug). `lint { abortOnError = true }`.
- Icono adaptativo `mipmap-anydpi-v26/ic_launcher` con fondo `#EF6A3A` a sangre y
  foreground vectorial centrado (sin borde blanco); el logo in-app usa
  `drawable/ic_launcher`.

## Tests

- `.\gradlew.bat testDebugUnitTest` — tests JVM de `UrlTools` (normalización, origen y
  validación de `ws_url`), `QrPayload` (JSON/URL+code), y `Wire` (replay de códigos crudos
  SENT/DELIVERED, fallback legado y frames de protocolo).
- `.\gradlew.bat lintDebug` (bloqueante) y `.\gradlew.bat assembleRelease`; CI en
  `.github/workflows/ci.yml`.

## Invariants

- Un SMS se envía como máximo una vez por `attempt_id`: `committed → sending` ocurre una
  sola vez (`JobStore.markSending`); `recoverCommittedJobs` solo retoma `committed`.
- `job_commit` repetido no reenvía; se ignora la transición si ya no está `accepted`.
- `SENT` exitoso = resultCode `RESULT_OK (-1)` o `0`; cualquier otro guarda
  `sent_code` y `sent_result_<code>` (o conserva el estado `delivered` si el recibo de
  entrega llegó antes) y reporta `job_failed` si el envío sigue en curso. El código crudo
  se reporta siempre como `result_code`/`receipt_code` (el `0` es solo fallback legado si
  nunca se recibió el broadcast SENT). `DELIVERED` análogo.
- Una fila `sending` más vieja que 120 s es **ambigua**: no se convierte en
  `job_failed("interrupted")` ni se reenvía; un SENT/DELIVERED tardío aún la resuelve y
  el servidor la cierra por expiración con gracia. `failed` sin recibo de entrega reporta
  `job_failed` con el motivo (`sent_result_<code>`, `expired`, etc.).
- No existe flag `synced`: todos los estados terminales (`sent`, `delivered`, `failed`)
  actualizados en las últimas 24 h se reenvían en orden en cada reconexión; si hay más de
  500 se conservan los 500 **más recientes**. El servidor es idempotente por `attempt_id`
  y reconcilia un `DELIVERED` que llegue antes del `SENT`. Retención local: terminales
  48 h; `accepted` sin confirmar 1 h; filas ambiguas `committed`/`sending` 24 h medidas
  por `created_at` (aunque `touchSending` refresque `updated_at`). La poda también corre
  en cada heartbeat, al arrancar y tras cada replay.
- Desvincular o emparejar de nuevo detiene el servicio, limpia prefs/cola y borra todas
  las filas de `JobStore`, de modo que jobs de un servidor nunca se reproducen ni se
  envían a otro. La identidad del token queda ligada al origen del servidor: editar la URL
  a otro origen se rechaza y obliga a desvincular y emparejar; el servicio además se niega
  a conectar si `wsUrl` no valida contra `serverUrl`.
- Un `job_offer` vencido se rechaza usando la hora del servidor (`server_time`);
  nunca se envía un OTP expirado. La recuperación de `committed` y el chequeo de
  expiración en esa ruta esperan a que `server_time` esté disponible; al expirar se emite
  el estado de inmediato (`pushJobState`).
- Antes del primer desbloqueo solo se usa almacenamiento protegido por dispositivo y
  componentes `directBootAware`; con la SIM PIN-locked el worker puede conectar pero
  `SmsManager` no tendrá una suscripción utilizable hasta introducir el PIN.
- En MIUI/HyperOS el arranque automático requiere **Autostart** activado en Seguridad;
  `cmd appops set com.opencuotp.worker 10008 allow` solo no persiste al reiniciar en
  MIUI 12.5.

## Side Effects

Envía SMS reales, mantiene una conexión WSS persistente, adquiere wake lock y arranca en
boot (incluso antes del primer desbloqueo). Edita `worker_jobs.db` en almacenamiento
protegido por dispositivo. La UI lee el buffer `WorkerLog` (no persistente).
