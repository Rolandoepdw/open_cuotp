# internal/store — contrato (EGM)

Persistencia SQLite (driver `modernc.org/sqlite`, sin CGO). Una conexión (`SetMaxOpenConns(1)`)
serializa escrituras; migraciones SQL embebidas en `migrations/`.

## Interface

- `Open(path) (*Store, error)` aplica migraciones; `Close`, `Secret(name)`.
- Settings: `GetSettings`, `UpdateSettings`, `ValidateSettings`, `EffectiveTTL`,
  `EffectiveMaxAttempts`, `DayBounds`.
- Admins/sesiones: `EnsureBootstrapAdmin`, `AuthenticateAdmin`, `UpdateAdminPassword`,
  `CreateSession`, `GetSession`, `DeleteSession`.
- Apps/plantillas: `CreateApp`, `GetApp`, `GetAppByKeyHash`, `ListApps`, `UpdateApp`,
  `RotateAppKey`, `DeleteApp`, `CreateTemplate`, `GetTemplate`, `GetTemplateByPurpose`,
  `ListTemplatesByApp`, `UpdateTemplate`, `DeleteTemplate`.
- Dispositivos/SIM: `CreateDevice`, `GetDevice`, `ListDevices`, `UpdateDevice`,
  `SetDeviceStatus`, `RevokeDevice`, `SetPairingCode`, `FindDeviceByPairingCode`,
  `CompletePairing`, `DeviceByTokenHash`, `ApplyTelemetry`, `GetSim`, `ListSimsByDevice`,
  `ListAllSims`, `UpdateSim`, `TitularSimIDForApp`, `SimUsageForRange`.
- OTP/jobs: `InsertOTPAndJob`, `GetOTPRequest`, `GetOTPRequestForApp`,
  `GetOTPByIdempotencyKey`, `MarkOTPVerified`, `RecordFailedOTPAttempt`,
  `SetOTPStatusAndClear`, `GetJob`, `GetJobByRequestID`, `CreateAttempt`, `GetAttempt`,
  `ListAttemptsByJob`, `MarkAttemptAccepted/Committed/Started/Failed/Sent`,
  `SetAttemptDeliveryResult`, `MarkJobSent`, `MarkJobFailedDispatch`,
  `MarkJobDelivered`, `MarkJobDeliveryFailed`, `ExpireStale`.
- Límites/métricas: `LastOTPRequestTime`, `CountOTPRequestsByPhoneInRange`,
  `CountSentJobsInRange`, `SumSentCostInRange`, `Metrics`, `MetricsBySIM`, `ListLogs`,
  `DeviceCounts`.
- Costo: `EffectiveSMSCost`, `EstimatedSMSCost`, `RoundMoney`.

## Invariants

- `sims`: una sola fila por `(device_id, slot)`; `phone_number` único cuando no es NULL;
  una SIM titular por app (índice único parcial en `titular_app_id`).
- `otp_requests`: `(app_id, idempotency_key)` único; una solicitud ↔ un job
  (`sms_jobs.otp_request_id UNIQUE`); `attempt_no` secuencial por job.
- `sms_jobs`: `sent_at` no nulo implica costo congelado (`cost_saldo`, `cost_cup`);
  `failed` de etapa `delivery` conserva `sent_at`/costo; `failed` de etapa `dispatch` no.
- `MarkJobSent` limpia `otp_requests.code_ciphertext`; las transiciones son idempotentes
  (segunda llamada devuelve `false`).
- `RecordFailedOTPAttempt` bloquea al alcanzar `max_attempts` y borra el cifrado.
- `ExpireStale`: jobs `queued` vencidos → `failed/dispatch/expired`; OTP `pending`
  vencidos → `expired` (o `failed` si el job falló en dispatch); nunca degrada un job ya
  enviado.
- `UpdateSim` con `TitularAppID` transfiere la titularidad limpiando la SIM anterior.
- `UpdateSettings`/`UpdateApp`/`CreateTemplate` validan en el borde.

## Side Effects

Escrituras SQLite en `DATABASE_PATH` (WAL). No hace red. Pruebas:
`internal/store/store_test.go`.
