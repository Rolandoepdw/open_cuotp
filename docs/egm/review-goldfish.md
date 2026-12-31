# Goldfish Review — OpenCuOTP v1

Two fresh-context adversarial reviews ran after the first complete implementation:
one on the Go backend/web and one on the Android worker, cross-checked against the
server WebSocket protocol. No P0 blockers were reported. Every P1/P2 finding was
verified against the code, fixed, and covered where practical.

## Backend findings → resolution

| # | Sev | Finding | Resolution |
|---|---|---|---|
| 1 | P1 | Login limiter trusted client `X-Forwarded-For` and was non-atomic (`allow`/`fail`), so header rotation or concurrent attempts bypassed the limit. | `loginLimiter.reserve` now atomically prunes/checks/records an attempt under one mutex before `AuthenticateAdmin`; `clientIP` uses only the TCP peer (`RemoteAddr`), never forwarding headers. Test: `TestLoginLimiterReservationIsAtomic` (40 concurrent → exactly 8 allowed). |
| 2 | P1 | Daily SMS quotas/budgets counted only `sent_at IS NOT NULL` after `sendMu` was released, so concurrent or in-flight sends could overshoot. | `store.UsageInRange` counts sent-in-day plus all `queued` jobs; service performs quota/budget checks under `sendMu` before inserting the job, reserving its slot. Tests: `TestQueuedJobsReserveQuotaAndBudget` (quota and budget while first dispatch is blocked in flight). |
| 3 | P1 | Budget pre-checks used only the global estimate, ignoring per-SIM cost overrides. | `store.MaxEffectiveSMSCost` computes the highest effective CUP price across global + all SIM overrides; reservations multiply queued+new by that value. Test: high-cost SIM override (100 CUP) blocks a 50 CUP budget. |
| 4 | P1 | Pool result phase could exit as ambiguous on timer/disconnect while a terminal `job_sent`/`job_failed` was already buffered in the waiter channel; removing the waiter discarded it. | `drainBufferedEvents` processes leftover buffered events through the idempotent `handleUnrouted` path; returns sent/failed if found. Test: `TestDrainBufferedSentEventMarksJobSent`. |
| 5 | P2 | Pairing lookup and completion were separate; two concurrent requests could both consume a code. | `CompletePairing(ctx, code, ...)` performs a single conditional `UPDATE ... WHERE pairing_code_hash = ? AND pairing_expires_at > ?`; zero rows → `ErrNotFound`. Store test asserts single-use; `web/worker.go` uses it directly. |
| 6 | P2 | Dispatch never checked `SendingEnabled`, so an in-flight job could still be offered after the kill switch. | Dispatch loop fails queued jobs with `sending_disabled`; service maps it to `503 sending_disabled` (fresh and replayed). Tests: `TestDispatchFailsWhenSendingDisabled`, service kill-switch test. |
| 7 | P2 | Device live partial rendered with empty settings/usage, always showing 0 SMS / 0 CUP after HTMX refresh. | Partial now reuses `deviceLives` with real settings, SIM views and today's usage. E2E test asserts the partial shows `1 SMS` and `300.00 CUP` after one send. |
| 8 | P2 | JSON decoder accepted trailing garbage after a valid object. | `decodeJSON` now requires the second decode to return `io.EOF`; anything else is `invalid_json`. |

## Android findings → resolution

| # | Sev | Finding | Resolution |
|---|---|---|---|
| 1 | P1 | `replayPending` set `synced=1` as soon as OkHttp buffered a frame (no server ack); a drop before flush lost the terminal event, and marking could race newer state. | Removed the `synced` concept. Terminal states (`sent`, `delivered`, `failed`) are replayed for the last 24 h on every reconnect; server handlers are idempotent per `attempt_id`. |
| 2 | P2 | Rows left in `sending` after a process kill were never recovered or replayed. | `JobStore.listStaleSending` + `WorkerService.sweepStaleSending` mark rows older than 120 s as `failed/interrupted` at startup and on each heartbeat; dispatched state is then replayed. |
| 3 | P2 | Replay backlog was capped at 100 once per connect and live pushes never became prunable. | Replay selects up to 500 terminal jobs from the last 24 h on every reconnect; prune deletes terminal rows after 7 days regardless of sync state; accepted rows after 1 h. |
| 4 | P2 | Delivery failure arriving before SENT was dropped. | `markDeliveryFailed` accepts `sending` and `sent`; `Wire.jobEvents` treats any row with a delivery code as sent and emits `job_sent` + `job_delivery_failed`. |
| 5 | P2 | Expiry checks used the phone wall clock and ignored `server_time`. | `serverOffsetMs` derived from `welcome`, `config` and `heartbeat_ack`; expiry comparisons in offer/commit/recovery use `serverNowMs()`. |
| 6 | P2 | `handleLocalJobChanged` coroutine could touch a closed DB after `onDestroy`. | DB access in that coroutine (and close) is guarded; all service coroutines catch teardown exceptions. |
| 7 | P2 | `QUICKBOOT_POWERON` branch had no manifest action; `MY_PACKAGE_REPLACED` unregistered. | Both actions added to `BootReceiver`'s intent filter and handled. |
| 8 | P2 | Authentication rejection (401/403) caused an endless reconnect loop with wake lock and FGS. | `handleAuthRejected` sets `workerEnabled=false`, updates status to «Token rechazado», closes the socket and stops the service; UI shows the rejection and asks to re-pair. |
| 9 | P2 | Uppercase schemes (`HTTPS://host`) failed URL validation. | Scheme is lowercased before ws/wss conversion and URI validation in `UrlTools.normalizeBaseUrl`. |
| 10 | P2 | Kotlin sources `WorkerService.kt` and `MainActivity.kt` had double-encoded Spanish literals (e.g. `invÃ¡lida`). | Re-encoded both files as proper UTF-8; verified no mojibake markers remain and strings render correctly in the built APK. |

## Verification after fixes

- `go test -count=1 ./...` → all packages `ok`.
- `go vet ./...` → clean.
- `.\gradlew.bat assembleDebug assembleRelease` → `BUILD SUCCESSFUL`.
- Railway redeploy after fixes → health `200`, worker reconnect online.
- Release APK reinstalled on Redmi 15; service connects when the app is opened.
  (Note: `MY_PACKAGE_REPLACED`/`BOOT_COMPLETED` background FGS start was not observed
  to auto-start the service on HyperOS during the APK reinstall; opening the app starts
  it immediately. Confirm after a real reboot when the hotspot dependency allows it.)

## Addendum — findings from real-device v1.0.1 rollout (31 Dec 2026)

Two issues surfaced only under real E2E timing and were fixed after the initial review.

| # | Sev | Finding | Resolution |
|---|---|---|---|
| A1 | P1 | A `DELIVERED` receipt can reach the server **before** `job_sent` on a slow send (Redmi 8 took ~6 s from start to SENT). `applyDelivery` stored the raw delivery code on the attempt and retried for 2 s while the job was still `queued`, then gave up. When `job_sent` arrived later, `markSent` set the job to `sent` without checking the stored receipt, leaving `send_status:"sent"` and delivery metrics at 2/3 despite raw `DELIVERED -1`. | `markSent` now calls `reconcileStoredDelivery`, which re-reads the attempt's `delivery_result_code` and transitions the job to `delivered` (codes `-1`/`0`) or `failed` with `failure_stage:"delivery"` (any other code). Tests: `TestMarkSentReconcilesEarlyDeliveryReceipt`, `TestMarkSentReconcilesEarlyDeliveryFailure`. Verified in production: after redeploy the worker replay of `otp_23ae9856e32dff51d8589a4c` moved it from `sent` to `delivered`; delivery metrics became 3/3 (100 %). |
| A2 | P1 | After a reboot the worker did not come back on Android 10 (FBE): `BOOT_COMPLETED` is not delivered until the first unlock, and pairing/queue lived in credential-encrypted storage. Once direct-boot support was added, MIUI 12.5 still rejected the boot broadcast (`BroadcastQueueInjector: Unable to launch app … process is not permitted to auto start`) until the real **Autostart** toggle in SecurityCenter was enabled; `cmd appops set com.opencuotp.worker 10008 allow` alone did not survive a reboot. | Worker 1.0.1: `Prefs` and `JobStore` moved to device-protected storage (pairing auto-migrates from CE storage on first unlock); `WorkerService`, `BootReceiver`, `SmsStatusReceiver` are `directBootAware`; `BootReceiver` handles `LOCKED_BOOT_COMPLETED`. MIUI/HyperOS Autostart was enabled from the Security app UI on both phones. Verified on Redmi 8: reboot at 09:20:33 with `mDreamingLockscreen=true` (never unlocked), `BootReceiver` started the FGS at 09:21:23 and `/healthz` showed `online_devices: 2`. Redmi 15 was not rebooted because it provides the PC hotspot. |

Operational caveats:

- Redmi 15 (HyperOS) has v1.0.1 and «Background autostart» enabled but its boot
  path was not exercised to avoid dropping the hotspot.
- Redmi 8 occasionally reboots on its own and has SIM PIN + phone PIN. Direct boot
  lets the worker reconnect over Wi-Fi before unlock, but a PIN-locked SIM cannot send
  SMS until the PIN is entered; no further reboots should be issued unattended.
- `JobStore` after 1.0.1 uses a new device-protected database; the old CE database is
  abandoned (in-flight/unsent local rows are recovered through server timeouts/replay).

Re-verification: `go test -count=1 ./...` and `go vet ./...` clean; `assembleDebug` and
`assembleRelease` `BUILD SUCCESSFUL`; `aapt2` shows `versionName=1.0.1`, `versionCode=2`,
`directBootAware=true` on service/receivers incl. `LOCKED_BOOT_COMPLETED`.
