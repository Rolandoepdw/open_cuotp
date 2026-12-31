# Goldfish Adversarial Audit — Android Worker Business Logic & Reliability

- **Repo:** `C:\Rolando\AProjects\open_cuotp` (read-only; no repo files modified, no commits, no device access)
- **Domain:** Android worker (`com.opencuotp.worker`) business logic / reliability + server protocol cross-check
- **Date:** 2026-12-31
- **Base inspected:** `a38a039` (worker v1.0.2, `versionCode 3`); server protocol at same HEAD
- **Method:** Static review of all Kotlin sources, manifests, layout/resources, Gradle files, and server protocol handlers (`internal/pool`, `web`, `internal/store`, `internal/otp`), plus:
  - JVM reproduction with the exact OkHttp 4.12.0 client configuration from `WorkerService.kt` (temp dir below).
  - SQLite simulation of the exact `JobStore.kt` SQL predicates and `Wire.kt` event ordering.
- **Temp artifacts (not in repo):** `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-android\`
  - `WsHandshakeHangTest.java` / `WssHandshakeHangTest.java` / `WsRejectTest.java`
  - `sim_jobstore.py`
- **Excluded by instruction:** security threat-model topics (token storage security, crypto, permission security). No devices were touched; no repo files edited.

---

## Findings (ordered by severity)

### F1 — P1 — VERIFIED — WebSocket handshake has no timeout; worker can wedge forever in `connecting=true`

**Files:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:100-108`, `:276-301`, `:245-261`, `:303-320`, `:569-607`

**Code excerpts**

```kotlin
// WorkerService.kt:100-108
private val httpClient: OkHttpClient by lazy {
    OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.MILLISECONDS)   // <-- no read timeout at all
        .writeTimeout(20, TimeUnit.SECONDS)
        .pingInterval(20, TimeUnit.SECONDS)
        .retryOnConnectionFailure(true)
        .build()
}
```

```kotlin
// WorkerService.kt:276-301
private fun ensureConnection() {
    if (!prefs.paired || !prefs.workerEnabled) return
    synchronized(this) {
        if (connected || connecting) return   // <-- no age check, no way out while connecting==true
        connecting = true
    }
    ...
    try { ... socket = httpClient.newWebSocket(request, SocketListener()) }
    catch (e: Exception) { connecting = false; ... scheduleReconnect("bad_url") }
}
```

```kotlin
// WorkerService.kt:245-261 (network callback)
override fun onAvailable(network: Network) {
    if (!connected && prefs.paired && prefs.workerEnabled) {
        backoffMs = 1500L
        reconnectJob?.cancel()
        ensureConnection()      // returns immediately if connecting==true
    }
}
```

`connected` becomes `true` only in `onOpen` (`:346-350`); `connecting` is cleared only in `onOpen`, `onFailure`/`onClosed` → `scheduleReconnect` (`:303-308`), `handleAuthRejected`, or `onDestroy`. There is no watchdog/timeout and no reconnect timer while a handshake is pending. `onAvailable` only calls `ensureConnection()`, which early-returns on `connecting==true`; `MainActivity.onResume` → `ensureRunning` → `onStartCommand` → `ensureConnection()` also early-returns.

**Evidence (reproduced on JVM with OkHttp 4.12.0, the app's exact version and builder settings)**

`WsHandshakeHangTest` mirrors the builder (`connectTimeout=15s`, `readTimeout=0`, `writeTimeout=20s`, `pingInterval=20s`) and connects to a TCP server that accepts and reads the upgrade request but never responds:

```
mode=app observe=8s finished=false event=NONE
mode=app observe=26s finished=false event=NONE     (past connectTimeout 15s AND pingInterval 20s)
mode=read5 observe=8s finished=true event=onFailure@5109ms: java.net.SocketTimeoutException: timeout
mode=call5 observe=8s finished=true event=onFailure@5065ms: java.io.InterruptedIOException: timeout
```

`WssHandshakeHangTest` (TLS upgrade to a TCP server that accepts and never responds; `connectTimeout=2s`, `readTimeout=0`):

```
wss tls-stall (connectTimeout=2s, readTimeout=0): finished=false event=NONE
```

So even TLS-handshake stalls are not bounded by `connectTimeout`; without `readTimeout`/`callTimeout` (or an app-level watchdog) OkHttp never invokes `onOpen`/`onFailure`. The worker stays in "Conectando…" until the user toggles the service, force-stops the app, or the process is recreated. A network change does not recover it. Opening the app does not recover it either.

**Additional hazard (SUSPECTED, same area):** `socket = httpClient.newWebSocket(request, SocketListener())` assigns the handle only after `newWebSocket` has already enqueued the call. The listener guards every callback with `if (webSocket !== socket) return` (`:571, :576, :592, :598`). If OkHttp invokes `onFailure` extremely quickly on its dispatcher thread (e.g., immediate `UnknownServiceException` for cleartext rejection in release, before the assignment executes), the failure callback is discarded and `connecting` remains `true` permanently — the same wedge without any network stall.

**Impact:** Persistent OTP gateway silently stops reconnecting; the server sees the device offline (`offline_after=30s`); all OTP traffic fails over to other phones or returns 503. Requires on-device user action to recover. Compatible with the audit brief's field observation of a disconnect that did not reconnect on its own.

**Recommended direction (not implemented):** Bound the handshake phase with a timeout that the worker controls (e.g., record a `connectingSince` and let `ensureConnection`/timer cancel and reset attempts older than ~20–30s; or enforce a handshake-only timeout such as a per-call timeout/watchdog without timing out the established WebSocket), and make the failure path recover `connecting` even when a callback is lost/mismatched (e.g., assign/clear the socket under the same lock used by the listener, and on `onAvailable` force-reset an in-flight attempt of excessive age). Verify with the local stalled-handshake harness.

---

### F2 — P2 — VERIFIED (logic; impact conditional on phone clock skew) — Startup recovery checks committed-job expiry with the phone clock (`serverOffsetMs` is always 0 at that point)

**Files:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:89-91`, `:110-131`, `:274`, `:409-414`, `:484-495`; docs claim: `docs/egm/review-goldfish.md:29`

**Code excerpts**

```kotlin
// WorkerService.kt:89-91
/** server_time - phone clock, so expiry checks do not trust the phone clock. */
@Volatile
private var serverOffsetMs = 0L

// WorkerService.kt:110-131 (onCreate)
scope.launch {
    try {
        sweepStaleSending()
        jobStore.prune()
        recoverCommittedJobs()          // runs before the socket is even opened
    } catch (e: Exception) { ... }
}

// WorkerService.kt:274
private fun serverNowMs(): Long = System.currentTimeMillis() + serverOffsetMs

// WorkerService.kt:484-495
private fun recoverCommittedJobs() {
    val now = serverNowMs()             // offset==0 because no welcome/config/heartbeat_ack yet
    for (job in jobStore.listCommitted()) {
        if (job.expiresAt > 0 && now >= job.expiresAt) {
            if (jobStore.markFailed(job.attemptId, "expired")) {
                WorkerLog.add("Orden vencida antes de enviar")
                // note: no pushJobState here either
            }
        } else {
            startSmsForJob(job)
        }
    }
}
```

`serverOffsetMs` is only updated in `applyServerTime()` (`:409-414`), called from `welcome`, `config`, and `heartbeat_ack`. Connections start only in `onStartCommand` → `ensureConnection()` (after `onCreate`), and recovery runs once at the start of `onCreate`. Therefore `recoverCommittedJobs()` normally evaluates expiry against the raw phone wall clock, not server time. `docs/egm/review-goldfish.md:29` states the fix covers recovery ("expiry comparisons in offer/commit/recovery use `serverNowMs()`"), but the offset is unset at that call site. `sweepStaleSending()`/`prune()` using phone time is internally consistent (both compare against phone-written `updated_at`); only the cross-machine `expires_at` comparison is affected.

**Impact (conditional):** After a service restart / process kill / reboot with a `committed` job:
- Phone clock **ahead** of server by more than the remaining TTL: a still-valid committed job is marked `failed("expired")` and never sent; replay reports `job_failed(expired)`; the OTP is lost (client polling goes pending → failed).
- Phone clock **behind** server: an already-expired OTP can be sent via `SmsManager` (SMS cost incurred, code rejected by verify).
- Even with the right clock, the expired branch at `:488-490` does not `pushJobState`; if recovery happens to run after the initial `replayRecent` snapshot, the locally-failed row is not reported until a later reconnect (server eventually expires it via `ExpireStale`, so lower impact).

No misbehavior occurs when the phone clock is accurate (normal NTP/RTC case); the defect is that the documented "server_time" invariant is not actually in force on the crash-recovery path.

**Recommended direction:** Do not perform expiry-based send/discard decisions for recovered committed jobs until `hello`→`welcome`/`config` (or a `heartbeat_ack`) has supplied `server_time`; e.g., defer `recoverCommittedJobs()` until after `applyServerTime` on first connect, or pass the server offset into recovery and push state for rows transitioned during/after replay.

---

### F3 — P3 — VERIFIED — `DELIVERED` (or delivery failure) processed before `SENT` silently drops the raw `SENT` result code and SENT failure

**Files:** `android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt:136-145`, `:148-157`, `:159-183`; `android/app/src/main/java/com/opencuotp/worker/net/Wire.kt:43-67`; contract: `android/README.md:39-41`, `README.md:161-162`

**Code**

- `markDelivered` accepts `state IN ('sending','sent','delivered')` → moves `sending → delivered`.
- `markDeliveryFailed` accepts `state IN ('sending','sent')` → moves `sending → failed`.
- Later `markSent` accepts only `state IN ('committed','sending')` → returns `false`; `markFailed` accepts only `('accepted','committed','sending')` → returns `false`.
- `Wire.jobEvents` for `delivered`/`failed-with-delivery-code` always emits `job_sent` with `result_code = job.sentCode ?: 0` (`Wire.kt:63`).

**Evidence (`sim_jobstore.py`, exact SQL predicates copied from `JobStore.kt` and `Wire.kt` logic)**

```
== normal SENT->DELIVERED ==
  markSent(-1)=True, markDelivered(-1)=True
  final row: {state: delivered, sent_code: -1, delivery_code: -1}
  Wire: job_started; job_sent(result_code=-1); job_delivered(receipt_code=-1)

== DELIVERED(-1) before SENT(-1) ==          (the ordering observed in field test otp_23ae9856...)
  markDelivered(-1)=True, markSent(-1)=False
  final row: {state: delivered, sent_code: None, delivery_code: -1}
  Wire: job_started; job_sent(result_code=0); job_delivered(receipt_code=-1)

== DELIVERY_FAILED(64) before SENT(-1) ==
  markDeliveryFailed(64)=True, markSent(-1)=False
  final row: {state: failed, sent_code: None, delivery_code: 64, error: delivery_failed_64}
  Wire: job_started; job_sent(result_code=0); job_delivery_failed(receipt_code=64)

== DELIVERED(-1) before SENT failure(3) ==   (contradictory ordering; shown for completeness)
  markDelivered(-1)=True, markFailed('sent_result_3')=False
  final row: {state: delivered, sent_code: None, delivery_code: -1}
  Wire: job_started; job_sent(result_code=0); job_delivered(receipt_code=-1)
```

**Impact:** When the operator's delivery broadcast is processed before the SENT broadcast (documented real behavior on the Redmi 8, where SENT took ~6 s), the raw `SENT` code is lost forever and replayed to the server as `0` instead of `-1` (or whatever the device reported). Server stores `sms_attempts.sent_result_code = 0`; the dashboard raw-code evidence is wrong and contradicts the README/contract ("guarda el código crudo", "los códigos crudos se reportan como result_code"). In the (rarer, contradictory) ordering where `DELIVERED` arrives before a failing `SENT`, the send failure is ignored and the job is reported as sent+delivered. No SMS is lost or duplicated; server behavior is otherwise correct because `0` is accepted as OK (`internal/pool/manager.go:635-637`).

**Recommended direction:** Allow `markSent` to record `sent_code` when the row is already `delivered` (and when state is `failed` only due to a delivery receipt, if that ordering should be preserved), without regressing terminal state semantics; alternatively, persist raw SENT/DELIVERED results independently of the row's state field so neither can erase the other.

---

### F4 — P3 — VERIFIED — "Token rechazado" state is not persisted; after process death the UI misreports the worker as manually stopped and restart attempts fail silently

**Files:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:366-383`; `.../service/WorkerLog.kt:14-15`; `.../ui/MainActivity.kt:477-485`, `:517-522`; `.../data/Prefs.kt:82-84`; `.../service/BootReceiver.kt:8-19`

**Behavior (from code)**

- `handleAuthRejected` persists only `prefs.workerEnabled = false` and sets the in-memory `WorkerLog.status = "Token rechazado"`; then `stopSelf()`.
- `WorkerLog.status` is a process-local static initialised to `"Sin iniciar"`.
- `MainActivity.refreshUi()` decides the rejected banner solely from `paired && status == "Token rechazado"`.
- `BootReceiver` → `ensureRunning` refuses to start when `workerEnabled == false`.

**Scenario:** Device token is revoked (or re-paired from the panel) → worker receives 401/403 → stops, `workerEnabled=false`, UI shows "Token rechazado" while the process lives. If the app process is later killed (MIUI/HyperOS reclaim, user swipe, reboot), reopening the app shows `status = "Sin iniciar"`; `tokenRejected` is false, `!prefs.workerEnabled` wins, so the UI displays:

- `tvConnState = "Servicio detenido"` (`MainActivity.kt:483`)
- `tvServiceState = "Servicio detenido manualmente. No se enviarán SMS."` (`:520`)
- button "Iniciar servicio" enabled (`:516`).

Tapping "Iniciar servicio" sets `workerEnabled=true`, starts the service, which hits 401/403 again, stops, and only then restores the "Token rechazado" text. If the user does not tap it, the device stays offline through reboots with no hint that re-pairing is required. Re-pairing remains possible only after the user manually unpairs (the pairing group is hidden while `paired==true`).

**Impact:** Misleading operational state and an apparently non-working "Iniciar servicio" button after process restart in the exact recovery flow the UI is supposed to guide; no data loss.

**Recommended direction:** Persist the rejection reason (e.g., a `token_rejected` pref/flag cleared on unpair or successful pairing and on successful auth) and derive the UI state from prefs rather than the in-memory log; keep `ensureRunning` blocked while rejected and route the user to unpair/re-pair.

---

### F5 — P3 — VERIFIED — Replay query (`ORDER BY updated_at ASC LIMIT 500`) starves the newest terminal rows when >500 rows are updated within 24 h; pruning only runs on start/reconnect

**Files:** `android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt:205-217`, `:219-229`; `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:55`, `:503-520`; feasibility: `web/handlers_devices.go:301-345`, `internal/store/devices.go:456`

**Code**

```kotlin
// JobStore.kt:205-217
fun listReplayable(sinceMs: Long, limit: Int = 500): List<LocalJob> {
    ... "state IN ('sent','delivered','failed') AND updated_at >= ?" ...
    "updated_at ASC", limit.toString()
}
```

`WorkerService.REPLAY_LIMIT = 500` and `replayRecent()` sends exactly the rows returned by this query on every reconnect; there is no unsynced marker or newer-first priority.

**Evidence (`sim_jobstore.py`)** — 501 terminal rows within the window:

```
total terminal rows in window: 501
replayed count: 500
newest row included? False
oldest row included? True
omitted rows: ['att500']
```

**Impact:** With more than 500 terminal jobs in the trailing 24 h (configurable: SIM `daily_limit` accepts up to `100000`, `internal/store/devices.go:456`; 3 SIMs × >167/day, or 2 devices with raised limits reaches this; current default 30/SIM/day is ~60–120/day and safely below the cap), the most recent rows — exactly the ones most likely to hold an unreplayed `SENT`/`DELIVERED` from the disconnect — are omitted on reconnect. They can only be replayed on a later reconnect if older rows have aged out of the 24 h window; if the socket then stays up, the terminal events may never reach the server before the 24 h window expires. Server jobs then appear `queued` → `failed(expired)` during the OTP TTL even though SMS was sent/delivered. Default production limits keep this latent.

Secondary, minor: `prune()` runs only in `onCreate` (`WorkerService.kt:124`) and at the end of `replayRecent()` (`:515`), i.e., only on process start or reconnect; a worker that keeps one WebSocket open for weeks never prunes, so accepted rows (>1 h) and terminal rows (>7 days) accumulate indefinitely locally (query correctness is unaffected because replay filters to 24 h; growth is small at current volume).

**Recommended direction:** Make replay prioritize the newest/actually-unsynced rows (or paginate through all rows in the window until caught up), and schedule periodic pruning independent of reconnects.

---

### F6 — P3 — VERIFIED — Persistent notification is reset to "Conectando con el servidor…" on every `onStartCommand` while already connected

**Files:** `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:133-143`, `:216-223`, `:346-358`; callers: `.../sms/SmsStatusReceiver.kt:54`, `.../ui/MainActivity.kt:164`

**Code**

```kotlin
// onStartCommand (:133-143)
startForegroundCompat("Conectando con el servidor…")
if (networkCallback == null) registerNetworkCallback()
ensureConnection()        // no-op when connected == true; no notification refresh
```

`handleSocketOpen` sets the correct text ("Conectado y escuchando", `:354`) only in `onOpen`. Any later `startForegroundService` on the already-running service re-delivers `onStartCommand` and re-issues `startForeground(NOTIF_ID, notification)` (`:216-223`), overwriting the text, while `ensureConnection()` returns early and nothing restores it. `ensureRunning` is called from `MainActivity.onResume` (`:164`) and from `SmsStatusReceiver` on every persisted state change (`:54`).

**Impact:** Cosmetic/observability: after opening the app or after the first `SENT`/`DELIVERED` receipt, the ongoing notification says "Conectando con el servidor…" indefinitely while the worker is actually connected, until the next real reconnect. The in-app status (from `WorkerLog.status`) remains correct. Low severity.

**Recommended direction:** In `onStartCommand`, choose the notification text from the current state (`connected` → connected text, otherwise connecting), or call `updateNotification` after `ensureConnection()` when already connected.

---

## Checked-and-clean coverage (no material defect found)

1. **Wire protocol compatibility (worker ↔ server)**
   - Worker `hello` fields (`type`, `app_version`, `android_version`, `model`, `is_charging`, `sims[{slot,present,carrier,signal_level}]`, `battery_level`) match `workerMsg`/`store.Telemetry` in `internal/pool/protocol.go:60-73`, `internal/store/devices.go:51-67`.
   - `heartbeat` matches and triggers `heartbeat_ack` with `server_time` (`manager.go:186-203`).
   - Worker handles `welcome` (`server_time`), `config` (`heartbeat_interval_seconds`, `server_time`), `heartbeat_ack`, `job_offer` (`job_id`, `attempt_id`, `slot`, `phone`, `body`, `expires_at`), `job_commit` (`attempt_id`): field names and units (epoch ms) match `protocol.go:75-118` and `service.go:260-283`.
   - Worker emits `job_accept`, `job_reject(reason)`, `job_started`, `job_sent(result_code)`, `job_failed(reason)`, `job_delivered(receipt_code)`, `job_delivery_failed(receipt_code)`; all match `workerMsg` and server handlers (`manager.go:178-216`, `:640-720`). Reason strings match `cleanReason` charset.
   - Replay prefix order `started → sent → delivered | delivery_failed` is accepted by all idempotent server paths (`markSent` + `reconcileStoredDelivery`, `MarkJobDelivered`/`MarkJobDeliveryFailed`, `handleUnrouted`), including delivery arriving before SENT on the server (`internal/pool/manager.go:580-720`; commit `3fb0123`).
2. **Single-send invariant (`attempt_id` at-most-once locally)**
   - `markSending` is an atomic conditional UPDATE `WHERE state='committed'`; only `startSmsForJob` calls `SmsSender.send`; duplicate `job_commit` is ignored by `transitionAcceptedToCommitted`; recovery lists only `committed`; no path resets a row to `committed`. Verified by reading `JobStore.kt` and `WorkerService.kt`; `sqlite3` predicate semantics verified (`sim_jobstore.py` affinity check).
3. **Auth rejection (401/403) detection and stop**
   - Verified with OkHttp 4.12.0 (`WsRejectTest`) that HTTP 401/403 upgrade rejections deliver `onFailure(..., response)` with `response.code == 401/403`, and 200/500 also call `onFailure`, so the worker's `response?.code` branch works. `handleAuthRejected` closes the socket, disables the worker, stops reconnects and `stopSelf()`s. (Persistence/UI defect is F4; detection itself is sound.)
4. **Reconnect/backoff/heartbeat mechanics (other than F1)**
   - Exponential backoff 1.5s→30s with 0–500 ms jitter, reset on open and on `onAvailable`; heartbeat restarts on `config`; heartbeat loop sweeps stale sends; OkHttp `pingInterval(20s)` is documented to fail the WebSocket when a pong is not received within the interval, which recovers silent half-open sockets after the handshake has completed (the handshake itself is the F1 exception); `onFailure`/`onClosed` guarded by socket identity to ignore stale callbacks; duplicate reconnect jobs are harmless because `ensureConnection` is guarded by `synchronized`/`connected`/`connecting`.
   - Network callback registered once; `onAvailable` only when disconnected; `onLost` not needed because ping failure drives recovery.
5. **Service lifecycle / boot**
   - Manifest: `WorkerService` `directBootAware`, `foregroundServiceType="specialUse"` + `FOREGROUND_SERVICE_SPECIAL_USE` permission + `PROPERTY_SPECIAL_USE_FGS_SUBTYPE`; `SmsStatusReceiver` `directBootAware`, non-exported explicit component; `BootReceiver` `directBootAware` with `LOCKED_BOOT_COMPLETED`, `BOOT_COMPLETED`, `QUICKBOOT_POWERON`, `MY_PACKAGE_REPLACED`; debug manifest only flips `usesCleartextTraffic`. `START_STICKY` + `stopWithTask=false`; `START_NOT_STICKY` when unpaired/disabled; wake lock acquired/released with service; `workerEnabled` persisted so manual stop survives activity resume/reboot; `BootReceiver`/`SmsStatusReceiver` do not restart a manually stopped worker. Android docs confirm sticky FGS restarts are exempt from Android 12+ background-FGS-start restrictions and `BOOT_COMPLETED`/`LOCKED_BOOT_COMPLETED`/`MY_PACKAGE_REPLACED` and battery-optimization-exempt apps are exemptions (the README requires battery unrestricted for background receiver-triggered starts).
   - Production evidence in `docs/egm/checklist.md` covers direct boot before first unlock on Android 10 and Android 16.
6. **Prefs CE→DP migration**
   - `migrateLegacyStorage` guarded by `KEY_MIGRATED` or existing token, synchronized, copies typed values, sets `KEY_MIGRATED`, `commit()` (synchronous) before deleting legacy CE prefs; catches locked-storage errors and retries on next `Prefs` construction after unlock; `savePairing` sets `KEY_MIGRATED`; `clearPairing` leaves `server_url`/server identity intact and `paired` reflects token+ws_url. No defect found.
7. **Pairing flow, QR and URL normalization**
   - Server QR JSON is `{"v":1,"url":...,"code":...}` (`web/handlers_devices.go:22-26`, `:87-99`); worker reads `url`+`code` (`MainActivity.kt:247-270`). Pairing request fields (`code`, `model`, `android_version`, `app_version`) match `pairRequest` (`web/worker.go:37-42`); response fields (`device_token`, `ws_url`, `device_name`, `heartbeat_interval_seconds`, `device_id`) match. Pairing code formatting (`XXXX-XXXX`, uppercase, alnum-only, 8 chars) matches `otp.NormalizePairingCode`/`HashPairingCode` (`internal/otp/otp.go:353-383`) and server normalization makes hyphenated codes work. Release rejects `http://` (case-normalized scheme) and manifest blocks cleartext. `normalizeBaseUrl` handles uppercase schemes, ws/wss→http/https, trailing slashes, missing scheme, and invalid hosts. Error paths surface server `message`; busy guard; QR camera permission flow and pending-scan handling are correct. (CE→DP migration + pairing verified in production.)
8. **SMS sending / receipts / result classification**
   - `SmsSender`: selects `activeSubscriptionInfoList` entry with `simSlotIndex == slot`, `SmsManager.getSmsManagerForSubscriptionId` (<31) / `createForSubscriptionId` (≥31), explicit `PendingIntent.getBroadcast` to `SmsStatusReceiver` with `FLAG_MUTABLE` on S+ (required by SmsManager), distinct request codes for SENT/DELIVERED, explicit `attempt_id`/`job_id` extras; catches `SecurityException`/`IllegalArgumentException`/other with distinct reasons. `SmsManager.sendTextMessage` single-segment body is ensured server-side (`internal/otp/otp.go:231-247`).
   - `SmsStatusReceiver`: `directBootAware`, DP `JobStore`, persists before notifying service, closes store, triggers `ensureRunning`; classification `-1` or `0` = OK mirrors server `deliveryReceiptOK` (`manager.go:635-637`). Normal-order raw codes (`-1/-1`) stored correctly. (Ordering edge is F3.)
9. **Expiry / clock offset (offer/commit paths)**
   - `welcome` is the first frame before any offer (`ServeWS` enqueues welcome before readPump), so `serverOffsetMs` is populated before `job_offer`/`job_commit`; offer rejection threshold (`expiresAt - 200 ms`) and commit check align with server margins (`expiresAt - 250 ms` in `manager.go:365,462`). Expired offer emits `job_reject("expired")`; expired commit marks failed and pushes `job_failed("expired")`; server handles both (fail dispatch expired). The exception is startup recovery (F2).
10. **MainActivity UI logic**
    - All `findViewById` ids exist in `activity_main.xml`; ticker starts/stops with `onResume`/`onPause`; `uiScope` cancelled in `onDestroy`; `setBusy` disables pairing controls and service toggle; success path saves pairing then starts service; unpair stops service before clearing token; toggle start/stop persists `workerEnabled`; permission checklist includes `SEND_SMS`, `READ_PHONE_STATE`, `POST_NOTIFICATIONS` (API 33+), camera flow; battery request falls back to app settings; edge-to-edge insets applied only on API 35+ with system bars/cutout/IME padding.
11. **Multi-version compatibility**
    - `git show --stat 77c6e79` confirms v1.0.2 differs from v1.0.1 only in `build.gradle.kts` version, `MainActivity.kt` edge-to-edge block, layout `android:id="@+id/root"`, and evidence PNGs — no protocol/storage change. v1.0.1 added DP storage/`directBootAware`/`LOCKED_BOOT_COMPLETED` with prefs migration; wire protocol unchanged. Mixed v1.0.1 (Redmi 8/Android 10) and v1.0.2 (Redmi 15/Android 16) are protocol-compatible with the current server.
12. **Cross-check notes (backend-owned, not counted as worker findings)**
    - When a worker's explicit `job_failed` arrives after the server's 12 s `resultTimeout` waiter is gone, `handleUnrouted` marks the attempt/job failed dispatch rather than failing over (`internal/pool/manager.go:640-667`). Worker behavior is consistent with the protocol; failover policy is backend scope.
    - Replaying `SENT`/`DELIVERED` after the server already failed the job as `expired` (worker offline > OTP TTL) is ignored by `MarkAttemptSent`/`MarkJobSent`/`MarkJobDelivered` (status guards), so cost/status are not reconciled for late sends; backend scope, inherent to expiry.
    - `ws_url` from `/api/worker/pair` is used as returned; `MainActivity` rebuilds it via `UrlTools.wsUrlFromBase(base)` only for `Guardar URL` and as pairing fallback. If pair response ever lacked `ws_url` and the base had a non-root path, the derived path would be wrong; production server always returns `ws_url` and serves at root.

## Verification artifacts (temp, outside repo)

- `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-android\WsHandshakeHangTest.java` — OkHttp 4.12.0 handshake stall with app's builder; outputs included in F1.
- `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-android\WssHandshakeHangTest.java` — TLS handshake stall with `connectTimeout=2s`, `readTimeout=0`.
- `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-android\WsRejectTest.java` — confirms 401/403/500/200 upgrade rejections call `onFailure` with response code.
- `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-android\sim_jobstore.py` — JobStore SQL transitions + Wire.jobEvents + replay LIMIT 500 simulation.

No repo files were modified; no git commands other than read-only `git log`/`git show --stat` were used; no devices were contacted.
