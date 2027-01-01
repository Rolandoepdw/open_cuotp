# OpenCuOTP Android Worker — Goldfish Security Audit (fresh context)

- **Date:** 2027-01-01
- **Repository:** `C:\Rolando\AProjects\open_cuotp` @ `476c5df843054024b07f065dd8dbce0f9fca5069` (worker v1.0.4, versionCode 5)
- **Domain audited:** Android worker security (manifest/components, pairing/QR/URL trust, local token and SQLite storage, TLS/cleartext, WebSocket auth, logs/UI leakage, receivers/exported entry points, runtime permissions, notifications, signing/build config, dependency/build-chain risks, JVM tests, direct boot).
- **Method:** static review of the current tree; read-only inspection of the locally built release/debug APKs, merged manifests and signer certificates; local SQLite probe of the exact `JobStore.prune` predicates; review of the relevant backend pairing/WS contract only as it forms the Android trust boundary. No repo files were modified, no git commits, no device access, no SMS/production calls, and no secret files were printed.
- **Temp artifacts (outside repo):** `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-android\jobstore_retention_probe.py` and `...\okhttp\` (extracted OkHttp 4.12.0 classes for cleartext-enforcement verification).
- **Clean state:** `git status --short` returned empty after the audit.

## Summary (ordered)

| ID | Severity | Status | Title | Primary files |
|---|---|---|---|---|
| SEC-AND-01 | P2 | VERIFIED | Device token is not bound to the paired origin: URL change reuses it and server-supplied `ws_url` is trusted verbatim | `MainActivity.kt:345-356,364-385`; `WorkerService.kt:295-314` |
| SEC-AND-02 | P2 | VERIFIED | Release build silently falls back to debug signing when `keystore.properties` is absent (CI hits this); lint is non-blocking | `android/app/build.gradle.kts:26-46,54-56`; `.github/workflows/ci.yml:64-69` |
| SEC-AND-03 | P3 | VERIFIED | QR scan auto-pairs to an arbitrary server without confirmation (malicious QR grants SMS-gateway control) | `MainActivity.kt:247-270,272-310` |
| SEC-AND-04 | P3 | VERIFIED | `JobStore` keeps plaintext OTP bodies/phones; ambiguous `sending`/`committed` rows are never pruned; legacy CE DB is abandoned | `JobStore.kt:31-41,46-64,284-294`; `WorkerService.kt:613-620` |
| SEC-AND-05 | P3 | VERIFIED (config; D2D impact OEM-dependent) | `allowBackup=false` without `dataExtractionRules` can still allow Android 12+ D2D transfer of token and OTP DB | `AndroidManifest.xml:20-27` |
| SEC-AND-06 | P3 | VERIFIED | Unpair/re-pair does not clear `JobStore`; old job metadata is replayed to the new server and old `committed` rows can be sent | `MainActivity.kt:387-403`; `Prefs.kt:116-124`; `WorkerService.kt:450-455,623-660` |
| SEC-AND-07 | P3 | VERIFIED | `BootReceiver` exported with non-protected `QUICKBOOT_POWERON` action | `AndroidManifest.xml:62-73`; `BootReceiver.kt:8-18` |
| SEC-AND-08 | P3 | VERIFIED | Build/CI supply-chain and test-coverage hardening gaps | `gradle-wrapper.properties:1-7`; `ci.yml:20-21,47-48`; `build.gradle.kts:65-76` |

---

## Findings

### SEC-AND-01 — P2 — VERIFIED — Device token is not bound to the paired origin

**Title:** URL change reuses the existing `device_token` for a different server, and the pairing response `ws_url` is accepted without origin/scheme validation.

**Files:**
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:312-362` (`pairWithServer`, `ws_url` accepted at 345-346; response fields saved at 296)
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:364-385` (`saveServerUrl` keeps token, clears `authRejected`, re-enables worker, restarts service)
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:474-481` (paired screen shows/edits URL; layout `activity_main.xml:143-158,233-240`)
- `android/app/src/main/java/com/opencuotp/worker/data/Prefs.kt:57-67,102-114` (token and `ws_url` persisted independently; no origin association)
- `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:295-314` (`Authorization: Bearer $token` sent to whatever `prefs.wsUrl` contains)

**Impact / threat scenario (VERIFIED from code):**
1. **Server URL change leaks the old token.** The URL field and "Guardar URL" button remain available while paired (`groupPaired`). `saveServerUrl()` normalizes the new base URL, requires only `https://`, then assigns `prefs.serverUrl`/`prefs.wsUrl` while leaving `prefs.deviceToken` untouched, sets `workerEnabled=true`, clears `authRejected`, stops the old service and starts a new connection. The worker then sends `Authorization: Bearer <old token>` to the new host. If a user is tricked (phishing/lookalike domain), makes a typo, or migrates to another server, the new host receives a valid bearer token for the original server. That token can be used by an attacker to connect to the original `/ws/worker` as this device, receive `job_offer` frames containing recipient phone numbers and OTP SMS bodies, and report falsified `job_started`/`job_sent`/`job_delivered` states. The new server can also command the victim phone to send arbitrary SMS (the device immediately connects to the new host and accepts jobs).
2. **Pairing response redirects the token.** `pairWithServer()` takes `ws_url` from the pairing server JSON verbatim and `savePairing()` stores it. There is no app-layer check that `ws_url` uses `wss://`, has the same host/port as the URL the user entered, or even that it is HTTPS/WS valid. A compromised/misconfigured pairing server (or a response manipulated at the server/proxy layer) can point the freshly issued token at a different host. Cleartext is blocked in release by the manifest and OkHttp (verified below), so the practical redirect target is another HTTPS/WSS host; the origin-binding gap remains.
3. There is no confirmation dialog or warning that changing the URL reuses the credential; the UI text only says "URL guardada. Reconectando…".

**Evidence / repro (code-level):**
- `MainActivity.kt:375-378` assigns new URL fields but no `deviceToken`/`clearPairing()`; `Prefs.kt:61-67` keeps token in a separate key; `WorkerService.kt:313` adds `Authorization: Bearer $token`.
- `MainActivity.kt:345-351` sets `wsUrl = json.optString("ws_url")` with no validation; `Prefs.kt:102-113` persists it.
- Read-only APK/manifest check confirms release `usesCleartextTraffic=false`; OkHttp 4.12.0 `RealConnection` enforces `Platform.isCleartextTrafficPermitted` (verified by decompiling the cached OkHttp jar), so cleartext `http://`/`ws://` is not a separate release issue, but HTTPS/WSS cross-origin redirect is.
- Unit tests cover URL normalization only (`UrlToolsTest.kt`), not origin binding or URL-change token handling.

**Recommended direction (do not implement here):**
- Treat a server-origin change as a new pairing: clear the device token and require a fresh pairing code, or explicitly confirm and rotate/re-pair. Do not send an existing token to a different host.
- Validate the pairing response `ws_url`: require `wss://` (release), and require same host/port as the normalized pairing base URL (or explicit user confirmation of the origin if cross-origin is a supported deployment).
- Keep the token associated with the origin/server identity and refuse to reuse it after URL edits; add a UI confirmation that mentions credential re-pairing.

---

### SEC-AND-02 — P2 — VERIFIED — Release build silently falls back to debug signing; CI green despite missing signing config

**Files:**
- `android/app/build.gradle.kts:21-47` (release block: 26 `isMinifyEnabled=false`, 30-42 reads `android/keystore.properties`, 43-45 `signingConfig = signingConfigs.getByName("debug")`)
- `android/app/build.gradle.kts:54-56` (`lint { abortOnError = false }`)
- `.github/workflows/ci.yml:64-69` (`testDebugUnitTest`, `lintDebug`, `assembleRelease`; no keystore material or signature verification step)
- `.gitignore:22-23` (keystore directory and `keystore.properties` ignored; verified untracked with `git check-ignore` / `git ls-files`)

**Impact / threat scenario (VERIFIED from build logic):**
- In any checkout without `android/keystore.properties` (the normal clean CI checkout and any developer machine without the keystore), `assembleRelease` succeeds and produces `app-release.apk` signed with the IDE/CI-generated **debug** key. CI will report green and there is no post-build `apksigner verify`/certificate check.
- A "release" artifact signed with a debug key cannot update a legitimately signed production install; if distributed/sideloaded it creates a divergent, untrusted install path, and anyone relying on a debug keystore (shared/known debug credentials or a reused runner key) could potentially sign a matching update. More generally, the silent fallback hides a release-signing misconfiguration instead of failing closed.
- `lint { abortOnError = false }` means security/correctness lint findings cannot fail CI either; `isMinifyEnabled=false` is not a security boundary by itself.
- **Current local artifact is not affected:** the locally built `android/app/build/outputs/apk/release/app-release.apk` was verified read-only: `versionName 1.0.4`, `versionCode 5`, no `debuggable` flag, `usesCleartextTraffic=false`, and `apksigner verify --print-certs` reports a release signer `CN=OpenCuOTP Worker, OU=Personal, O=OpenCuOTP, L=Havana, C=CU` (not `CN=Android Debug`). The debug APK is separate (`com.opencuotp.worker.debug`, `debuggable=true`, `usesCleartextTraffic=true`, debug signer). The defect is the fallback path and CI behavior.

**Evidence / repro:**
- Read the release `signingConfig` else-branch at `build.gradle.kts:43-45`; run CI-equivalent clean checkout `./gradlew assembleRelease` without `android/keystore.properties` and check `apksigner verify --print-certs` on the resulting artifact (expected: `Android Debug` signer). No secrets are required to reproduce.
- `git check-ignore` confirms `android/keystore.properties` and `android/keystore/` are ignored and untracked.

**Recommended direction (do not implement here):**
- Fail the release task if the release keystore/properties are missing (no debug fallback), or produce an explicitly unsigned release variant for CI that is never represented as distributable.
- Add a CI verification step checking the expected release signer certificate/`apksigner verify` and fail on mismatch; make lint fail on errors (`abortOnError=true`) or maintain an explicit baseline.

---

### SEC-AND-03 — P3 — VERIFIED — QR scan auto-pairs to an arbitrary server without confirmation

**Files:**
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:247-270` (`handleQrPayload`: sets URL/code, immediately `startPairing()`)
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:272-310` (`startPairing`: only validates normalized URL, release `https://` prefix and 8-char code; POSTs pairing code, saves token/ws_url, starts service)
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:320-362` (pairing request/response handling)
- `android/app/src/main/res/layout/activity_main.xml:166-208` (QR/code fields and buttons; no destination preview before pairing)
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:298-301` (only after success: "Emparejado con …", service starts)

**Impact / threat scenario (VERIFIED from code):**
- A QR payload (JSON `{url, code}` or plain URL containing `code=`) is fed directly into `etServerUrl`/`etCode` and `startPairing()` is invoked immediately. There is no confirmation dialog showing the normalized destination origin (and no indication that pairing grants control over SMS sending). A malicious QR (posted, sent in chat, or substituted for the panel QR) can pair the phone to an attacker-controlled HTTPS server with an attacker-chosen valid pairing code.
- Once paired, the attacker server receives the device token, model/Android/app version, and can issue `job_offer`/`job_commit` frames. The worker will call `SmsManager.sendTextMessage` to arbitrary phone numbers provided by the attacker (premium-rate/international/abuse SMS at the owner's expense) and report outcomes/tokens back. The release `https://` check only ensures TLS, not that the destination is the owner's server.
- Preconditions: user must scan an attacker-supplied QR from within the pairing screen and have granted SEND_SMS; no other bug is needed.

**Evidence / repro:**
- Code path above; unit tests do not cover QR trust/confirmation. A local static/unit test with a QR payload `{"url":"https://attacker.example","code":"ABCD-EFGH"}` reaches `startPairing()` without an intervening confirmation.

**Recommended direction (do not implement here):**
- After scanning a QR, display the normalized origin, code, and a clear warning ("this grants SMS control to this server") and require explicit confirmation before sending the pairing POST. Reject non-HTTPS/WSS and optionally require the code from the QR to be confirmed/manual on first pairing.

---

### SEC-AND-04 — P3 — VERIFIED — `JobStore` retains plaintext OTP bodies/phone numbers; ambiguous rows are never pruned; legacy CE DB abandoned

**Files:**
- `android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt:31-37` (device-protected SQLite DB `worker_jobs.db`)
- `JobStore.kt:43-64` (schema stores `phone` and `body` plaintext)
- `JobStore.kt:284-294` (`prune`: only `accepted` older than 1 h and terminal rows older than 7 days; no deletion of `committed`/`sending`)
- `JobStore.kt:267-282` (`listReplayable`: terminal rows within 24 h; replay window is 24 h, local retention 7 d)
- `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:607-620` (`sweepStaleSending` calls `touchSending`, refreshing `updated_at` every 120 s without ever resolving or deleting ambiguous `sending` rows)
- `android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt:98-113` (accepted rows store body/phone)
- Upgrade path from ≤v1.0.0: `JobStore` previously used credential-protected storage and moved to device-protected storage in `9beb455` (v1.0.1); there is no `deleteDatabase`/cleanup of the old CE `worker_jobs.db` anywhere in the current tree (verified by search).

**Impact / threat scenario (VERIFIED):**
- Every OTP SMS body (including the 6-digit code while valid, and expired code/PII afterwards) and recipient phone number is stored plaintext in `worker_jobs.db`. Terminal rows remain for 7 days even though replay only uses 24 h; accepted non-committed rows remain up to 1 h.
- Rows in `sending` (SMS receipt lost/process killed) are deliberately kept ambiguous, but `sweepStaleSending()` calls `touchSending()` which refreshes `updated_at` indefinitely; `prune()` never deletes `sending` or `committed` rows. A lost receipt therefore leaves the phone number and OTP body indefinitely, and repeated ambiguous sends grow the DB without bound. `committed` rows that are never resolved (e.g., service never restarts) also persist indefinitely.
- The database is in device-protected storage, readable before first unlock by design and only app-sandbox/FBE-protected (no app-level encryption). A rooted/exploited device, debug build, or forensic extraction exposes long-retained OTP codes and customer phone numbers. On devices upgraded from v1.0.0, the old credential-protected DB is abandoned rather than deleted, leaving another copy of old jobs (including phone/body) on disk.
- Local probe (`jobstore_retention_probe.py`, exact SQL predicates) output:
  `remaining after prune(now): ['comm', 'send', 'sent_new']` — `committed`/`sending` rows older than 8 days survive `prune`, and `replay query now: ['sent_new']` shows the 24 h replay window.

**Evidence / repro:**
- `python C:\Users\Rolando\AppData\Local\Temp\opencode\sec-android\jobstore_retention_probe.py` (SQLite `:memory:` with the exact schema and DELETE predicates from `JobStore.prune`).
- Code references above; `rg "deleteDatabase|worker_jobs"` shows only the constructor name and no legacy CE cleanup.

**Recommended direction (do not implement here):**
- Minimize retained payload: clear/mask `phone`/`body` once the job is terminal or after the OTP TTL; keep only what replay needs (IDs/status/codes) or encrypt at rest.
- Prune ambiguous rows after server expiry + grace while preserving uncertainty semantics (clear payload, keep tombstone/status), and cap DB growth. Schedule pruning independently of reconnects (heartbeat already calls it; ensure ambiguous rows age out safely).
- On first run after upgrading from ≤v1.0.0, delete the legacy credential-protected `worker_jobs.db` (and `-wal`/`-shm`) after migration/abandonment or migrate and purge it.

---

### SEC-AND-05 — P3 — VERIFIED (config; D2D impact OEM-dependent) — `allowBackup=false` without `dataExtractionRules` can still transfer token and OTP DB via Android 12+ D2D

**Files:**
- `android/app/src/main/AndroidManifest.xml:20-27` (`application` has `android:allowBackup="false"` and no `android:dataExtractionRules` / `android:fullBackupContent`)
- Merged release manifest verified: attributes include `allowBackup=false`, `usesCleartextTraffic=false`; no `dataExtractionRules` attribute.
- `Prefs.kt:14-18` (token in `device_sharedpref` on device-protected storage)
- `JobStore.kt:31-37` (jobs in `device_database`)

**Impact / threat scenario (VERIFIED config; Android documented behavior):**
- Android's backup docs state that for apps targeting Android 12 (API 31)+, on devices from some manufacturers `android:allowBackup="false"` disables cloud backup/restore but **does not disable device-to-device (D2D) transfers** for the app. `dataExtractionRules` with an explicit `<device-transfer>` exclusion is required to stop that path; without any rules, D2D transfer is fully enabled by default.
- On such an OEM, a phone-to-phone migration could copy the device-protected `opencuotp_worker` SharedPreferences (server URL + `device_token`) and `worker_jobs.db` (customer phone numbers/OTP bodies) to the new phone, duplicating the device credential and sensitive OTP history. The old phone may still hold/use the token as well. `allowBackup=false` is therefore not a complete mitigation for the backup/transfer threat on targetSdk 36.

**Evidence / repro:**
- Merged manifest/AAPT output has `android:allowBackup=false` and no `dataExtractionRules`; Android Auto Backup docs (verified 2026-12) document the manufacturer-dependent D2D behavior and the `device_root`/`device_file`/`device_database`/`device_sharedpref` domains. No device D2D test was performed (out of scope/no device access).

**Recommended direction (do not implement here):**
- Add `android:dataExtractionRules="@xml/data_extraction_rules"` with both `<cloud-backup>` and `<device-transfer>` sections excluding `root`, `file`, `database`, `sharedpref`, `device_root`, `device_file`, `device_database`, and `device_sharedpref` (as appropriate), or store the token in Android Block Store/Keystore-protected storage not included in transfer.

---

### SEC-AND-06 — P3 — VERIFIED — Unpair/re-pair does not clear `JobStore`; old jobs cross the pairing boundary

**Files:**
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:387-403` (`confirmUnpair` stops service and calls `prefs.clearPairing()`, but never clears `JobStore`)
- `android/app/src/main/java/com/opencuotp/worker/data/Prefs.kt:116-124` (`clearPairing` removes only prefs keys; no DB cleanup)
- `android/app/src/main/java/com/opencuotp/worker/ui/MainActivity.kt:296` + `Prefs.kt:102-114` (`savePairing` does not bind a pairing/server identity or purge old rows)
- `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:450-455` (`handleSocketOpen` calls `replayRecent` on every connection)
- `WorkerService.kt:534-553,623-635` (`recoverCommittedJobs` recovers every local `committed` row after welcome/config, regardless of which server created it)
- `WorkerService.kt:643-660` (`replayRecent` sends all terminal jobs in last 24 h to the current server)
- `WorkerService.kt:591-605` (`startSmsForJob` sends stored phone/body for recovered committed jobs)

**Impact / threat scenario (VERIFIED from code):**
- After unpair, the device-protected DB (up to 7 days of terminal rows, plus any ambiguous rows indefinitely) remains. If the phone is re-paired to another server/operator (or the same server after changing origin), `handleSocketOpen` replays the previous server's terminal job metadata (`job_id`, `attempt_id`, result/receipt codes/failure reasons) to the new server. Phone/body are not in the replay frames, but cross-server job identifiers/status metadata are disclosed and may cause server confusion if identifiers collide.
- If an old row is in `committed` state (crash/DB exception between `transitionAcceptedToCommitted` and `markSending`, or recovery not reached before unpair), it survives unpair. On the next connection to a new server, `recoverCommittedJobs()` checks expiry using the new server's `server_time`; if still within TTL (OTP TTL can be up to 3600 s; default 300 s), it calls `startSmsForJob` and sends the old SMS to the old recipient's phone/body, reporting `job_started` to the new server. That is a real stale-send/trust-boundary issue, though the precondition is a narrow crash window plus re-pairing within TTL.
- Local user data retention after "Desvincular" also contradicts a reasonable expectation of credential/device cleanup even though the dialog only promises token deletion.

**Evidence / repro:**
- Code path above; no call to `JobStore`/`deleteDatabase` in `confirmUnpair` or `clearPairing`. A state list of `committed` rows is returned by `JobStore.listCommitted()` without a server/pairing filter; `recoverCommittedJobs` is invoked on every `welcome`/`config` connection generation.

**Recommended direction (do not implement here):**
- Scope local jobs to a pairing/server identity (e.g., store pairing/server ID or token hash with each row), and on unpair/origin change either delete the DB or quarantine old rows so they can never be replayed or auto-sent to a new server. Require `committed` recovery only for the current pairing; clear all local job data on unpair (or ask the user).

---

### SEC-AND-07 — P3 — VERIFIED — `BootReceiver` exported with non-protected `QUICKBOOT_POWERON` action

**Files:**
- `android/app/src/main/AndroidManifest.xml:62-73` (`BootReceiver` `android:exported="true"`, actions `LOCKED_BOOT_COMPLETED`, `BOOT_COMPLETED`, `QUICKBOOT_POWERON`, `MY_PACKAGE_REPLACED`)
- `android/app/src/main/java/com/opencuotp/worker/service/BootReceiver.kt:8-18`
- `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:66-74` (`ensureRunning` gated on `paired && workerEnabled && !authRejected`)

**Impact / threat scenario (VERIFIED from manifest/code):**
- `BOOT_COMPLETED`, `LOCKED_BOOT_COMPLETED` and `MY_PACKAGE_REPLACED` are protected system broadcasts, but the legacy `android.intent.action.QUICKBOOT_POWERON` action is not in the AOSP protected-broadcast set. Because `BootReceiver` is exported, a third-party app can send an explicit broadcast to it with that action.
- The handler calls `WorkerService.ensureRunning()`, which only starts the foreground service when the device is paired, `workerEnabled=true`, and not `authRejected`. When the service is not running but enabled (e.g., killed by the OS), any app can force a restart of the foreground service, wake lock, network callback, and WebSocket connection. Impact is limited to battery/CPU/connection DoS/annoyance; it does not bypass a manual stop (`workerEnabled=false`) or auth rejection. Still, exported=true is unnecessary for system-only broadcasts and expands the attack surface.

**Recommended direction (do not implement here):**
- Set `android:exported="false"` on `BootReceiver` (non-exported receivers still receive system broadcasts sent by the system, same-app, or same-UID components), or remove the vendor-specific `QUICKBOOT_POWERON` action / protect with a signature permission. Verify on the target OEM that boot broadcasts still arrive.

---

### SEC-AND-08 — P3 — VERIFIED — Build/CI supply-chain and test coverage hardening gaps

**Files:**
- `android/gradle/wrapper/gradle-wrapper.properties:1-7` (`distributionUrl` HTTPS, `validateDistributionUrl=true`, but no `distributionSha256Sum`)
- `.github/workflows/ci.yml:20-21,47-48` (`actions/checkout@v4`, `actions/setup-go@v5`, `actions/setup-java@v5` pinned to mutable tags, not commit SHAs); `:64-69` runs tests/lint/build without signature verification
- `android/app/build.gradle.kts:54-56` (`lint { abortOnError = false }`), `:26-27` (`isMinifyEnabled=false`), `:65-76` dependencies without dependency verification/lock files (`gradle/verification-metadata.xml`, lockfiles absent)
- Dependencies: `com.journeyapps:zxing-android-embedded:4.3.0` (old QR-scanner wrapper; `com.google.zxing:core:3.5.3` explicitly pinned) processes untrusted QR input; no known CVE was identified in this review, but no SCA/dependency audit tooling is configured.
- JVM tests: only `UrlToolsTest.kt` and `WireTest.kt` exist (`android/app/src/test/...`); no tests for `JobStore` retention/state transitions, `Prefs` migration/clear, pairing URL/`ws_url` validation, QR payload parsing, `WorkerService` recovery/replay, or `BootReceiver`.

**Impact / threat scenario (VERIFIED configuration):**
- A compromised/tampered Gradle distribution, dependency resolution, or mutable GitHub Action tag could inject code into builds; the build has no checksum/dependency verification or release signature gate. Lint cannot fail on security-relevant findings, and security-sensitive pairing/storage logic has no automated regression coverage. `isMinifyEnabled=false` is not a vulnerability by itself (obfuscation is not a security boundary) but leaves symbols/strings easy to inspect.
- This is hardening/supply-chain risk, not a confirmed exploitable defect in the current app.

**Recommended direction (do not implement here):**
- Add `distributionSha256Sum` for the Gradle distribution; pin GitHub Actions to full commit SHAs; add Gradle dependency verification/lockfiles and an SCA check; make lint blocking; add JVM/Robolectric tests for URL/origin binding, JobStore retention/prune, unpair/re-pair cleanup, Prefs migration/authRejected, and WorkerService replay/recovery; confirm whether the old zxing wrapper can be updated or replaced.

---

## Checked-clean coverage / accepted design risks (not counted as findings)

1. **Manifest components/exported surface (except SEC-AND-07):**
   - `WorkerService` `exported=false`, `foregroundServiceType="specialUse"`, `directBootAware=true`, matching `FOREGROUND_SERVICE_SPECIAL_USE` permission and `PROPERTY_SPECIAL_USE_FGS_SUBTYPE`.
   - `SmsStatusReceiver` `exported=false`, `directBootAware=true`; custom SENT/DELIVERED actions receive only explicit PendingIntent broadcasts to this component. No exported provider/FileProvider/WebView/deep link. `MainActivity` is the launcher (exported=true is expected for MAIN/LAUNCHER) and handles no intent extras/deep links; `onResume` only calls gated `ensureRunning` and refreshes UI.
   - Merged manifest inspected: zxing `CaptureActivity` has no intent-filter and no `exported=true` (defaults false for targetSdk 36); `androidx.startup.InitializationProvider` is `exported=false`; `androidx.profileinstaller.ProfileInstallReceiver` is exported but requires `android.permission.DUMP` (signature/privileged protection).
   - `BootReceiver` exposed non-protected action is SEC-AND-07; system broadcasts still work with `exported=false`.

2. **PendingIntent mutability / SMS receiver:**
   - `SmsSender.kt:36-50`: explicit `Intent(context, SmsStatusReceiver::class.java)` with distinct request codes for SENT/DELIVERED and explicit `attempt_id`/`job_id` extras. `FLAG_MUTABLE` on API 31+ is required for `SmsManager` result delivery; the receiver is non-exported and the PendingIntent is not exposed to other apps. No implicit intent or exported callback. Request codes are derived from `attemptId.hashCode()` (`reqBase`/`reqBase+1`); a numeric hash collision between two concurrent server-supplied attempt IDs is theoretically possible but requires the trusted server to choose colliding IDs and would only misattribute receipt state, not send an extra SMS — noted as low-value hardening, not reported.
   - Notification content `PendingIntent.getActivity(...)` uses `FLAG_UPDATE_CURRENT or FLAG_IMMUTABLE`, explicit `MainActivity`, request code 0; no mutable notification PendingIntent.

3. **Cleartext / TLS / URL validation:**
   - Release merged manifest and APK: `usesCleartextTraffic=false`; debug manifest overrides `true` only for the `.debug` applicationId. URL normalization (`UrlTools.kt:8-47`) lowercases schemes, rejects schemes other than http/https/ws/wss, maps ws/wss→http/https, requires a host, and release UI checks reject `http://` after normalization. Unit tests cover uppercase schemes, ws/wss conversion, missing scheme, invalid schemes/hosts, and endpoint building.
   - OkHttp 4.12.0 is used with default TLS (`SSLSocketFactory`/hostname verification; no custom `TrustManager`/`HostnameVerifier`, no pinning). Release targetSdk 36 trusts system CAs; no user-added CA opt-in. Pinning is not required for a self-hosted, user-configurable server URL. Verified in cached OkHttp `RealConnection` bytecode that cleartext traffic is rejected via `Platform.isCleartextTrafficPermitted` (in addition to the manifest).
   - `ws_url` from the pairing response bypasses the app-level `UrlTools` scheme/host check; covered under SEC-AND-01 (release still blocks cleartext through OkHttp/manifest).

4. **WebSocket auth/token handling/logs:**
   - Token is sent only in `Authorization: Bearer <token>` header (`WorkerService.kt:311-314`), never in URL/query; no logging interceptor or `android.util.Log`/`println` in the worker sources. 401/403 is handled by persisting `authRejected`, disabling service and stopping reconnect loop (`WorkerService.kt:477-498`, `Prefs.kt:92-97`).
   - `WorkerLog` is an in-memory 120-line ring buffer (no persistence); no token or OTP body is logged. Phone numbers are masked to last 4 digits in job logs (`maskPhone`, `WorkerService.kt:705-707`); pairing log only includes server-supplied device name; UI displays status/last-send/log lines and does not show token or SMS body. Exception messages could contain URL/host/JSON parser context but not Authorization header or OTP body in reviewed paths.
   - Notification text is generic (`Conectando…`, `Conectado y escuchando`, `Reconectando…`), channel `VISIBILITY_PRIVATE`, no phone/OTP/token. Old pre-existing channels are not updated, but even generic text has no sensitive payload.

5. **Runtime permissions:**
   - Declared permissions are minimal for function: INTERNET, ACCESS_NETWORK_STATE, SEND_SMS, READ_PHONE_STATE, RECEIVE_BOOT_COMPLETED, WAKE_LOCK, FOREGROUND_SERVICE, FOREGROUND_SERVICE_SPECIAL_USE, POST_NOTIFICATIONS, REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, CAMERA. No READ_SMS/RECEIVE_SMS/READ_PHONE_NUMBERS/location/contacts/storage. Dangerous permissions are requested only from the user-driven "Conceder permisos" flow; CAMERA is requested on scan demand; battery exemption is user-launched. `SmsManager`/`SubscriptionManager` calls catch `SecurityException` and return failure reasons.

6. **Local storage / backup / secrets:**
   - `allowBackup=false` present; release and debug manifests verified. Keystore files and `keystore.properties`/`local.properties` are gitignored and untracked; no `.jks`/keystore/token secrets tracked in Git (`git ls-files` check found only `.env.example`). No secret contents printed.
   - Prefs/DB are app-private; `SharedPreferences` and SQLite use parameterized queries/ContentValues; no external storage. DB state transitions are atomic (`transitionAcceptedToCommitted`, `markSending`, `markSent`/`markDelivered` conditional UPDATEs), so a normal duplicate commit cannot send an SMS twice. SQLite WAL enabled.
   - **Accepted design risk (direct boot/token at rest):** `device_token` and `server_url` are stored plaintext in app-private device-protected SharedPreferences (`Prefs.kt:14-18,57-67`), not Keystore-wrapped; `JobStore` is device-protected (`JobStore.kt:31-37`). This is required by the documented direct-boot invariant (`android/README.md:15-25,32-36,79-81`): the worker can boot/connect/send before first unlock, and a locked/stolen device remains a live SMS worker until revoked in the panel. No app exploit/root path was found; release is non-debuggable and `adb backup` is disabled by `allowBackup=false`. Recommend (defense-in-depth) Keystore wrapping where compatible with direct boot, shorter-lived/revocable tokens, and an explicit runbook for immediate server-side revoke on device loss.
   - Debug build is `debuggable=true` and `usesCleartextTraffic=true` but has separate applicationId `com.opencuotp.worker.debug` and debug signing; do not pair a production server from the debug APK (ADB `run-as`/cleartext exposure is expected for debug).

7. **URL/QR/server protocol cross-check:**
   - Pairing request fields (`code`, `model`, `android_version`, `app_version`) and response fields (`device_token`, `ws_url`, `device_name`, `heartbeat_interval_seconds`, `device_id`) align with the server pairing handler; QR JSON/URL handling works with the panel format. Release rejects `http://`; debug allows it for LAN tests. Transfer of metadata (URL/device name) to UI is expected; no HTML/WebView injection surface.
   - Pairing code is not logged; code length/format check (8 alphanumeric after filtering) matches server normalization; transient code is cleared from the field on success. Single-use/expiry enforcement is server-side (out of Android scope).
   - `server_time` is used for offer/commit/recovery expiry after welcome/config; startup recovery now waits for server time in v1.0.3 (AUD-17). Phone wall-clock skew between heartbeats was noted as a residual low-risk timing consideration (heartbeat_ack refreshes offset), not a material finding.

8. **APK verification performed (read-only, no secrets):**
   - Release APK: package `com.opencuotp.worker`, versionName `1.0.4`, versionCode 5, minSdk 26, targetSdk 36, no `debuggable`, `allowBackup=false`, `usesCleartextTraffic=false`; signer certificate `CN=OpenCuOTP Worker, OU=Personal, O=OpenCuOTP, L=Havana, C=CU`, SHA-256 `6cb156e15a3842db0525ea27711ba200dca748cb84f0949c00422b16c41728c9` (release, not Android Debug).
   - Debug APK: package `com.opencuotp.worker.debug`, `debuggable=true`, `usesCleartextTraffic=true`, signer `CN=Android Debug` (expected for debug).
   - Release merged manifest contains expected service/receiver flags/permissions; no `dataExtractionRules` (SEC-AND-05).

## Verification limits

- No device/emulator or instrumented tests were run; no production endpoints, SMS, or secrets touched. Android backup/D2D transfer behavior is documented but not empirically tested on an OEM device (SEC-AND-05 labeled accordingly).
- Dependency vulnerability status was assessed only from versions visible in `android/app/build.gradle.kts`; no network SCA database/audit tool was run.
