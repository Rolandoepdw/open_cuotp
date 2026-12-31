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
  `GetOTPByIdempotencyKey`, `MarkOTPVerified`, `ReconcileVerifiedQueuedJobs`,
  `RecordFailedOTPAttempt`, `SetOTPStatusAndClear`, `GetJob`, `GetJobByRequestID`,
  `CreateAttempt`, `GetAttempt`, `ListAttemptsByJob`,
  `MarkAttemptAccepted/Committed/Started/Failed/Sent`, `SetAttemptDeliveryResult`,
  `MarkJobSent`, `MarkJobFailedDispatch`, `MarkJobDelivered`, `MarkJobDeliveryFailed`,
  `ExpireStale`, `RecoverOrphanedQueuedJobs`, `AttemptReservations`, `PurgeOldOTPRequests`.
- Límites/métricas: `LastOTPRequestTime`, `CountOTPRequestsByPhoneInRange`,
  `CountSentJobsInRange`, `SumSentCostInRange`, `Metrics`, `MetricsBySIM`,
  `MetricsByDevice`, `ListLogs`, `DeviceCounts`.
- Fechas: `LocalDayStart`, `DayBoundsForDate`, `CalendarDaysInclusive`.
- Costo: `EffectiveSMSCost`, `EstimatedSMSCost`, `MaxEffectiveSMSCostForApp`, `RoundMoney`.

## Invariants

- `sims`: una sola fila por `(device_id, slot)`; `phone_number` único cuando no es NULL;
  una SIM titular por app (índice único parcial en `titular_app_id`).
- `otp_requests`: `(app_id, idempotency_key)` único; una solicitud ↔ un job
  (`sms_jobs.otp_request_id UNIQUE`); `attempt_no` secuencial por job.
- `sms_jobs`: `sent_at` no nulo implica costo congelado (`cost_saldo`, `cost_cup`);
  `failed` de etapa `delivery` conserva `sent_at`/costo; `failed` de etapa `dispatch` no.
- `MarkJobSent` limpia `otp_requests.code_ciphertext`; las transiciones son idempotentes.
  Un `SENT` tardío puede reconciliar un job `failed/dispatch/expired|interrupted|dispatch_timeout`
  (con `sent_at` nulo) y fijar costo; nunca reconvierte un job enviado/entregado.
- `RecordFailedOTPAttempt` bloquea al alcanzar `max_attempts` y borra el cifrado.
- `ExpireStale`: OTP `pending` vencidos → `expired` (estado único, también para jobs que
  no llegaron a enviarse); jobs `queued` sin intento `committed/started` → `failed/dispatch/expired`;
  jobs con intento `committed/started` quedan ambiguos y reservados durante
  `AmbiguousAttemptGraceMs` (10 min) antes de cerrarse. Un OTP ya `verified` con job
  `queued` se reconcilia como `sent`/`delivered` usando su intento ganador y costo.
- `RecoverOrphanedQueuedJobs` (arranque): reconcilia verificados, cierra intentos
  `offered/accepted` y falla jobs sin intento `committed/started` como
  `failed/dispatch/server_restart`; deja ambiguos los `committed/started`.
- `AttemptReservations` cuenta intentos abiertos de jobs `queued` por SIM y dispositivo
  (reserva persistente); `PurgeOldOTPRequests` borra terminales anteriores al cutoff sin
  tocar pendientes ni jobs en cola.
- `LastOTPRequestTime` y `CountOTPRequestsByPhoneInRange` excluyen jobs con
  `failed/dispatch` (los fallos pre-envío no consumen cooldown ni cupo del destinatario).
- `UpdateSim` con `TitularAppID` transfiere la titularidad limpiando la SIM anterior.
- `UpdateSettings` valida TTL en minutos enteros (60–3600, múltiplo de 60) y zona horaria
  no vacía; `UpdateSettings`/`UpdateApp`/`CreateTemplate`/`UpdateTemplate` validan las
  plantillas contra los dígitos/TTL efectivos y rechazan cambios que las hagan superar
  160 caracteres GSM-7. `LocalDayStart`/`DayBoundsForDate` manejan DST (medianoche
  inexistente en La Habana) y `CalendarDaysInclusive` cuenta fechas calendario.

## Side Effects

Escrituras SQLite en `DATABASE_PATH` (WAL). No hace red. Pruebas:
`internal/store/store_test.go`.
