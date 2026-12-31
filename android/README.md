# android — contrato (EGM)

Worker nativo Kotlin (`com.opencuotp.worker`), `minSdk 26`, `targetSdk 36`, sin Google
Play Services. APK debug permiten `ws://`; release exige `wss://`. Versión actual
`1.0.2` (`versionCode 3`).

## Interface

- `ui.MainActivity` — vinculación por QR (`ScanContract`) o URL+código, estado del
  servicio, permisos, batería, iniciar/detener, desvincular, actividad.
  `applyEdgeToEdgeInsets` (API 35+) aplica al `ScrollView` raíz (`@id/root`) los insets
  de `systemBars | displayCutout` e `ime`, y fija iconos oscuros en las barras de
  sistema (`isAppearanceLightStatusBars/NavigationBars = true`); en API < 35 no altera el
  ajuste del sistema.
- `service.WorkerService` — foreground service `specialUse`, `directBootAware`, wake lock
  parcial, OkHttp WebSocket con `Authorization: Bearer`, heartbeat 15 s, backoff 1.5→30 s
  con jitter, callback de red, recuperación de jobs `committed`.
- `service.BootReceiver` — `LOCKED_BOOT_COMPLETED`, `BOOT_COMPLETED`,
  `QUICKBOOT_POWERON` y `MY_PACKAGE_REPLACED` → `WorkerService.ensureRunning` si está
  emparejado y habilitado. `directBootAware`.
- `sms.SmsSender` — `SmsManager.createForSubscriptionId(subId)` / getter API<31 según
  `slot`; PendingIntent explícitos a `SmsStatusReceiver`.
- `sms.SmsStatusReceiver` — `directBootAware`; acciones `com.opencuotp.worker.SMS_SENT` y
  `SMS_DELIVERED`.
- `sms.DeviceTelemetry` — batería/carga y estado de las dos ranuras SIM (operador,
  presencia, señal 0–4).
- `data.Prefs` — SharedPreferences en almacenamiento **protegido por dispositivo**;
  migra una sola vez el pairing desde almacenamiento cifrado por credencial cuando el
  usuario desbloquea tras actualizar. El token nunca se registra en logs.
- `data.JobStore` — SQLite en almacenamiento **protegido por dispositivo** (`attempt_id`
  PK) con estados `accepted → committed → sending → sent → delivered | failed`.
- `net.Wire` — JSON de protocolo; `jobEvents` reconstruye el prefijo idempotente.

## Invariants

- Un SMS se envía como máximo una vez por `attempt_id`: `committed → sending` ocurre una
  sola vez (`JobStore.markSending`); `recoverCommittedJobs` solo retoma `committed`.
- `job_commit` repetido no reenvía; se ignora la transición si ya no está `accepted`.
- `SENT` exitoso = resultCode `RESULT_OK (-1)` o `0`; cualquier otro guarda
  `sent_result_<code>` y reporta `job_failed`. `DELIVERED` análogo; los códigos crudos se
  reportan como `result_code` / `receipt_code`.
- No existe flag `synced`: todos los estados terminales (`sent`, `delivered`, `failed`)
  actualizados en las últimas 24 h se reenvían en orden en cada reconexión; el servidor
  es idempotente por `attempt_id` y reconcilia un `DELIVERED` que llegue antes del
  `SENT`. Las filas terminales se podan a los 7 días; las `accepted` viejas a la hora.
- Un `job_offer` vencido se rechaza usando la hora del servidor (`server_time`);
  nunca se envía un OTP expirado.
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
