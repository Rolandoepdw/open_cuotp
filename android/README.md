# android — contrato (EGM)

Worker nativo Kotlin (`com.opencuotp.worker`), `minSdk 26`, `targetSdk 36`, sin Google
Play Services. APK debug permiten `ws://`; release exige `wss://`.

## Interface

- `ui.MainActivity` — vinculación por QR (`ScanContract`) o URL+código, estado del
  servicio, permisos, batería, iniciar/detener, desvincular, actividad.
- `service.WorkerService` — foreground service `specialUse`, wake lock parcial,
  OkHttp WebSocket con `Authorization: Bearer`, heartbeat 15 s, backoff 1.5→30 s con
  jitter, callback de red, recuperación de jobs `committed`.
- `service.BootReceiver` — `BOOT_COMPLETED` → `WorkerService.ensureRunning` si está
  emparejado y habilitado.
- `sms.SmsSender` — `SmsManager.createForSubscriptionId(subId)` / getter API<31 según
  `slot`; PendingIntent explícitos a `SmsStatusReceiver`.
- `sms.SmsStatusReceiver` — acciones `com.opencuotp.worker.SMS_SENT` y `SMS_DELIVERED`.
- `sms.DeviceTelemetry` — batería/carga y estado de las dos ranuras SIM (operador,
  presencia, señal 0–4).
- `data.JobStore` — SQLite local (`attempt_id` PK) con estados `accepted → committed →
  sending → sent → delivered | failed`; `synced` marca eventos ya reenviados.
- `net.Wire` — JSON de protocolo; `jobEvents` reconstruye el prefijo idempotente.

## Invariants

- Un SMS se envía como máximo una vez por `attempt_id`: `committed → sending` ocurre una
  sola vez (`JobStore.markSending`); `recoverCommittedJobs` solo retoma `committed`.
- `job_commit` repetido no reenvía; se ignora la transición si ya no está `accepted`.
- `SENT` exitoso = resultCode `RESULT_OK (-1)` o `0`; cualquier otro guarda
  `sent_result_<code>` y reporta `job_failed`. `DELIVERED` análogo; los códigos crudos se
  reportan como `result_code` / `receipt_code`.
- Los eventos terminales (`sent`, `delivered`, `failed`) se persisten con `synced=0`; al
  reconectar se reenvían en orden y luego se marcan `synced=1`. Los duplicados son
  inofensivos porque el servidor es idempotente.
- Un `job_offer` vencido se rechaza; nunca se envía un OTP expirado.
- El token del dispositivo vive en `SharedPreferences` privadas; no se registra en logs.

## Side Effects

Envía SMS reales, mantiene una conexión WSS persistente, adquiere wake lock y arranca en
boot. Edita `worker_jobs.db` local. La UI lee el buffer `WorkerLog` (no persistente).
