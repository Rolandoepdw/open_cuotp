# OpenCuOTP Security Audit — Cryptography, Data/Secret Management, Config/Deployment, Supply Chain & Repo Hygiene

- **Repo:** `C:\Rolando\AProjects\open_cuotp`
- **HEAD:** `476c5df` (`docs: record green CI run and DST test note`)
- **Audit mode:** Read-only on repo (no repo edits, no commits). No production/device mutations. Did **not** open or print `.env`, `.tmp/railway-info.json`, or any keystore contents.
- **Probe workspace:** `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-data\repo` (clean `git archive HEAD` copy + added synthetic probe test, never in the real repo).
- **Date:** 2027-01-01

## Summary (ordered by severity)

| ID | Severity | Status | Title | Primary location |
|---|---|---|---|---|
| SEC-DATA-01 | P2 | VERIFIED (presence); exposure scope SUSPECTED offline | Real phone-number PII remains retrievable in Git history (old docs + tracked test binary) | Git commits `7f7b2d3`, `948f20d`, `fc36fc7`; `docs/audits/2026-12-31/JUDGE-RESOLUTION.md:131` |
| SEC-DATA-02 | P2 | VERIFIED | OTP HMAC/AES key is stored in the same SQLite DB as ciphertext/hash; a DB copy decrypts pending OTPs and reproduces code hashes | `internal/store/store.go:135-156`, `internal/otp/otp.go:69-81`, `internal/store/migrations/0001_init.sql:20-24` |
| SEC-DATA-03 | P2 | VERIFIED | Known default admin credential in `.env.example` is accepted; weak 8-char minimum and no default/breach/rotation guard | `.env.example:6`, `internal/store/admins.go:35,51-54`, `README.md:234` |
| SEC-DATA-04 | P2 | VERIFIED | Docker runtime image runs as root (no `USER`), with writable `/data` volume and no explicit runtime hardening | `Dockerfile:11-20` |
| SEC-DATA-05 | P3 | VERIFIED (code); POSIX runtime inferred | SQLite retention/manual delete is logical only: deleted PII/OTP rows remain in WAL/free pages (`secure_delete=0`) | `internal/store/otp_jobs.go:712-741`, `internal/store/store.go:58` |
| SEC-DATA-06 | P3 | VERIFIED (code); deployment config unverified | `Secure` cookie/HSTS fail-open defaults: cookie is non-Secure unless `PUBLIC_URL` is https or `COOKIE_SECURE=true`; no HSTS header; IaC leaves variables unmanaged | `internal/config/config.go:30-43`, `web/server.go:307-316,442-460`, `.env.example:7-8`, `.railway/railway.ts:16-18` |
| SEC-DATA-07 | P3 | VERIFIED (math/code); crack impact SUSPECTED | Pairing code is 40 bits and stored as unsalted SHA-256; public pairing endpoint has no rate limit | `internal/otp/otp.go:23,361-373,386-389`, `web/worker.go:44-62`, `internal/store/devices.go:208-250` |
| SEC-DATA-08 | P3 | VERIFIED (code); exploitability SUSPECTED | SQLite DB directory/file and manual backups lack strict permissions/encryption (0755 dir; default umask file; plaintext full-DB backup) | `internal/store/store.go:45-51`, `README.md:263-265` |
| SEC-DATA-09 | P3 | VERIFIED (code); device compromise SUSPECTED | Android worker stores bearer device token in plain SharedPreferences and full recipient phone + OTP SMS body in local SQLite (up to 7 days) in device-protected storage | `android/.../data/Prefs.kt:16-18,65-67`, `android/.../data/JobStore.kt:24-37,98-113,285-294` |
| SEC-DATA-10 | P3 | VERIFIED | Release Android build silently falls back to debug signing when keystore is absent (also in CI); `lint.abortOnError=false` makes lint fail-open | `android/app/build.gradle.kts:26-46,54-56`, `.github/workflows/ci.yml:64-69` |
| SEC-DATA-11 | P3 | VERIFIED (gaps); vulnerability status unverified offline | Supply-chain/CI hardening gaps: mutable action tags, Gradle wrapper without SHA-256, floating Docker base tags, no govulncheck/npm audit/Dependabot, stale Android deps, direct Go deps marked indirect | `.github/workflows/ci.yml:8-9,20-21,47-48`, `android/gradle/wrapper/gradle-wrapper.properties:1-7`, `Dockerfile:3,11`, `go.mod:5-20`, `android/app/build.gradle.kts:65-75` |

---

## SEC-DATA-01 — P2 — Real phone-number PII remains retrievable in Git history

**Status:** VERIFIED that historical blobs contain non-fictitious phone-like tokens and that the test binary blob is reachable from `main` history. Repo visibility was not checked over the network (remote is GitHub `Rolandoepdw/open_cuotp`; prior repo docs call the cleanup “limpieza pública”), so public exposure is SUSPECTED offline. Current HEAD is redacted/fictitious.

**Location:**
- Historical `docs/egm/audit-brief.md` and `docs/egm/checklist.md` in commits `948f20d` and `fc36fc7` (redacted later in `f48e30c`).
- Historical blob `.tmp/pool.test.exe` added in `7f7b2d3` and deleted from the index only in `92f8e18`; still present in the Git object database/history.
- Current-tree admission: `docs/audits/2026-12-31/JUDGE-RESOLUTION.md:129-134` (“`.tmp/pool.test.exe` (artefacto de 18 MB con números reales) eliminado del índice de Git”).

**Impact / threat scenario:**
- Anyone with read access to the repository (or any fork/clone/cache) can retrieve old commits and recover real personal phone numbers (SIM/device/test recipient numbers) and the 17.15 MB test binary. This permits privacy breach, SIM-swap/social-engineering targeting, and undermines the repo’s stated PII redaction. Deleting the file in a newer commit does not remove earlier blobs; `git log`/`git show 7f7b2d3:.tmp/pool.test.exe` still works.
- No API keys, device tokens, passwords, or private keys were found in reachable history by the safe regex scan (details in checked-clean coverage).

**Evidence / repro (safe, counts only; no values printed):**
- Current HEAD tracked files: all phone-like tokens in docs/tests match the fictitious `+535555xxxx` pattern; `.env`, keystores, and DB files are absent from tracked files and from all history (`git log --all -- <paths>` returned no commits for those paths).
- Safe history blob scan (`git rev-list --objects --all` + regex counts only, no matched values):
  - `git show 948f20d:docs/egm/audit-brief.md` and `:docs/egm/checklist.md`: 6 phone tokens each, 0 matching fictitious `+535555\d{4}` (i.e., 6 non-fictitious each).
  - Same files in `fc36fc7`: 6 non-fictitious each; in `f48e30c` and `HEAD`: 6 fictitious, 0 non-fictitious.
  - Blob `7f7b2d3:.tmp/pool.test.exe`: 17,988,096 bytes; 22 E.164 phone tokens, 21 fictitious / 1 non-fictitious (plus the literal string `ocp_live_` from compiled `otp.go`, not a leaked key; 0 `ocp_dev_`, 0 private-key markers). The commit message/prior audit resolution describe it as containing real numbers.
- `git log --all --name-status -- .tmp` shows `A .tmp/pool.test.exe` in `7f7b2d3`, `D .tmp/pool.test.exe` in `92f8e18`; `git cat-file -e HEAD:.tmp/pool.test.exe` fails, but `git cat-file -s 7f7b2d3:.tmp/pool.test.exe` returns 17988096.

**Recommended direction (do NOT implement here):**
- Treat as PII incident: rewrite Git history (e.g., `git filter-repo --invert-paths` for `.tmp/pool.test.exe` and old doc blobs, or rebuild history with redacted docs), force-push, and coordinate fork/cache cleanup. Removing files in a new commit is insufficient.
- Add pre-commit/CI secret+PII scanning including binary detection; keep artifacts/logs/screenshots out of version control via `.gitignore` + CI checks; rotate/notify any affected phone numbers if warranted per owner policy.

---

## SEC-DATA-02 — P2 — OTP HMAC/AES key co-located with ciphertext and hash in the SQLite database

**Status:** VERIFIED by code inspection and executable probe (DB-file-only copy decrypted pending OTP and reproduced its HMAC hash).

**Location:**
- `internal/store/migrations/0001_init.sql:20-24` (`app_secrets` table stores `value BLOB` plaintext)
- `internal/store/store.go:135-156` (`Secret` generates/reads 32-byte secret from DB)
- `internal/otp/otp.go:69-81,97-114,116-139` (HMAC/AES keys derived deterministically from that secret; AES-GCM with requestID AAD)
- `internal/service/service.go:259-271` (hash + sealed ciphertext stored on `otp_requests`)
- `cmd/opencuotp/main.go:62-70` (secret loaded solely from DB at startup and passed to service/web)
- `README.md:42-43,245-247` / design docs acknowledge encryption/secret at rest behavior

**Impact / threat scenario:**
- A copy of `/data/opencuotp.db` (manual backup, volume snapshot, leaked Railway volume/SSH access, accidental commit, or file read) is self-contained: it contains `otp_secret` **and** `code_hash`, `code_ciphertext`, phone/reference PII, admin bcrypt hashes, API-key/device-token hashes, and session/CSRF material.
- With only the DB copy, an attacker can:
  1. Read `otp_secret` from `app_secrets` and decrypt every pending OTP (`code_ciphertext`) for its request ID; pending codes are valid for the configured TTL (default 300 s).
  2. Recompute HMAC-SHA256 hashes offline for archived OTP requests (6-digit code = 1,000,000 candidates; trivial) even after ciphertext is cleared, because `code_hash` + secret persist (retention up to 90 days by default).
  3. Access PII (phones, references) and hashes; API key plaintext is not stored, but the OTP confidentiality claim for pending requests at rest does not hold against DB compromise.
- The encryption protects only against exposure of individual ciphertext columns, not the DB/backup as a whole; there is no external key source (env/secret manager/KMS) and no key rotation path/versioning.

**Evidence / repro:**
- Temp probe `TestSecProbeAtRestAndRetention` in the `sec-data` copy (no repo edits), synthetic data:
  - `server_secret_len=32`
  - insert pending OTP with `otp.SealCode(secret, otpID, "654321")` + `otp.HashCode(...)`, close store, copy only the main DB file, reopen copy
  - `db_copy_has_pending_and_secret=true`
  - `decrypt_from_db_copy_ok=true`
  - `hash_matches_from_db_copy=true`
- Output contained only booleans/lengths; no real secret or code copied.

**Recommended direction (do NOT implement here):**
- Do not persist the long-term OTP sealing/HMAC master key alongside ciphertext in the same DB. Inject it from an external secret store/env at boot (or wrap it with a KMS/env key), use key IDs/versioning to allow rotation (invalidate pending only, as designed), and document that pending OTPs are sensitive for their TTL.
- Consider clearing `code_hash` (and plaintext-equivalent material) once a request is terminal, and avoid long-lived backups containing `app_secrets` unless encrypted/access-controlled. Restrict DB/volume/backup access.

---

## SEC-DATA-03 — P2 — Known default admin credential accepted; weak password policy

**Status:** VERIFIED by code that the sample password string is accepted (length 13 ≥ min 8) and no default check exists. Whether `.env`/production actually uses it was not inspected (prohibited to read `.env`).

**Location:**
- `.env.example:6` (`ADMIN_PASSWORD=change-me-now`)
- `internal/store/admins.go:35` (`minPasswordLen = 8`), `:39-64` (`EnsureBootstrapAdmin` only checks length ≥ 8, lowercases username, default `admin`), `:86-104` (`UpdateAdminPassword` same length rule; no max/72-byte handling)
- `README.md:234-242` (tells user to copy `.env.example` and edit `ADMIN_PASSWORD`; default username `admin`)
- `web/auth.go:37-73` (login with `admin` + password; no forced password change on first login)

**Impact / threat scenario:**
- If an operator copies `.env.example` to `.env` and forgets/circumvents the edit instruction (or deploys a fresh non-DB environment with sample values), the dashboard admin account is `admin` / `change-me-now` — publicly known credentials on an internet-facing dashboard that controls SMS sending/spending, phone/SIM config, API keys, and OTP verification policies.
- Even with a custom password, the 8-character minimum is weak for a single internet-exposed admin (bcrypt offline cracking if DB/backup leaks) and bcrypt silently truncates passwords after 72 bytes (no max-length validation/warning), so long passphrases can collide.
- Default `HOST=0.0.0.0` (`.env.example:3`, config default) also exposes local dev instances to the LAN; README advertises localhost.

**Evidence / repro:**
- Code path: `EnsureBootstrapAdmin` returns error only when `len(password) < 8`; `"change-me-now"` has length 13 and is written as the initial bcrypt hash. No check against known/default values, no must-change flag, no startup warning beyond generic bootstrap log (`cmd/opencuotp/main.go:58-60`).
- `.env.example:1` comment already says “Never commit .env”; `.env.example` itself is tracked.

**Recommended direction (do NOT implement here):**
- Remove any real-looking working default from `.env.example` (use an obvious non-credential placeholder that fails validation, or leave blank with generation instruction), reject placeholder/known weak passwords in `EnsureBootstrapAdmin`/`UpdateAdminPassword`, raise minimum strength/length (and enforce bcrypt 72-byte limit or pre-hash), and consider forcing a password change on first login. Keep fail-closed behavior when `ADMIN_PASSWORD` is missing (already present for empty DB).

---

## SEC-DATA-04 — P2 — Docker runtime runs as root (no `USER`) with writable data volume

**Status:** VERIFIED by `Dockerfile` inspection (final stage based on `alpine:3.22`, no `USER` instruction; Alpine defaults to root; `/data` is writable by root and the DB is created there).

**Location:**
- `Dockerfile:11-20` (`FROM alpine:3.22`; `RUN apk add ...`; `WORKDIR /app`; `COPY --from=build`; `ENTRYPOINT`; no `USER`, no `--chown`, no read-only/least-privilege config)
- `internal/store/store.go:45-51` (creates DB directory with `0o755`; no owner/mode hardening)
- `README.md:250-259` (Railway volume `/data`)
- `.railway/railway.ts:8-18` (service/volume definition; no user/securityContext control)

**Impact / threat scenario:**
- The HTTP/API/WebSocket service is directly internet-exposed. Any RCE or file-write/path-traversal bug in the Go service, SQLite driver, or web stack executes as root inside the container and can read/write the whole container filesystem and `/data` volume (DB with PII, OTP secret, hashes, backups if present), install tools, or attempt container-escape primitives. A non-root user would constrain post-exploitation and protect volume files from other compromised processes.
- Root creation of `/data/opencuotp.db`/WAL means files are root-owned; if a non-root worker is later added, permissions will conflict unless handled.

**Evidence / repro:**
- `Dockerfile` has no `USER` line; `alpine` default UID 0. Static inspection only; no container build/run performed here.

**Recommended direction (do NOT implement here):**
- Add a dedicated non-root user/group in the final stage (`addgroup`/`adduser`), `COPY --chown`, `USER`, ensure `/data` ownership is initialized appropriately for the mounted volume (or entrypoint chown with least privilege), and consider read-only root filesystem/capability drops where Railway supports it. Ensure DB directory/file are `0700`/`0600`.

---

## SEC-DATA-05 — P3 — Retention and manual delete leave PII/OTP material in SQLite WAL/free pages

**Status:** VERIFIED by code review and probe. Logical deletion works (rows removed, cascades work, pending/queued protected), but physical remnants remain because SQLite `secure_delete` is off (default 0) and WAL mode retains old frames.

**Location:**
- `internal/store/otp_jobs.go:709-741` (`DeleteOTPRequest`, `PurgeOldOTPRequests` perform `DELETE` with FK cascade)
- `internal/store/store.go:58` (DSN enables WAL, synchronous=NORMAL, foreign_keys; no `secure_delete` pragma)
- `internal/pool/manager.go:58,72-96,109,126-128` (startup + every 6h purge; configurable `RETENTION_DAYS`, 0 disables)
- `internal/config/config.go:37` (default 90; negative/invalid falls back 90; `config_test.go` covers)
- `Dockerfile:18` (`RETENTION_DAYS=90` explicit)
- `README.md:130-131,244-245` claims old terminal requests are purged

**Impact / threat scenario:**
- After the documented 90-day retention (or an admin using “Eliminar registro”), deleted phone numbers, references, code hashes/ciphertext remnants remain recoverable from the SQLite WAL file and database free pages (until VACUUM/secure_delete/overwrite). An attacker with a DB/WAL/backup copy can recover PII or OTP material that retention was supposed to remove. This is a privacy/retention-compliance gap, not a remote exploit by itself.
- Note: the logical retention fix (AUD-20) is otherwise correctly wired and tested; this finding is about physical erasure guarantees.

**Evidence / repro (temp probe, synthetic marker/phone; no secrets):**
- Synthetic old terminal OTP with phone `+535555000222` and reference `RETENTION-PII-MARKER-9f3a`, marked failed dispatch, then `PurgeOldOTPRequests(cutoff=now-90d)`:
  - `pragma_secure_delete=0 journal_mode=wal wal_autocheckpoint=1000`
  - `purged_rows=1`
  - `rows_after_purge=0` (logical deletion verified)
  - `marker_in_main_after_purge_open=false`
  - `marker_in_wal_after_purge_open=true`
  - after `Close()`: `ret.db size=192512 marker=true` (marker bytes still in main DB file; WAL/shm removed by close checkpoint).
- Existing test `TestAuditPurgeOldOTPRequests` (`internal/store/audit_fixes_test.go:485-521`) verifies only SQL row absence, not physical bytes.

**Recommended direction (do NOT implement here):**
- Enable `PRAGMA secure_delete=ON` (or run controlled `VACUUM`/checkpoint after large purges) and consider truncating/rotating WAL; document that retention is logical vs physical; ensure backups/volumes are encrypted and access-controlled; add a test that scans DB bytes after purge if physical erasure is a requirement. Keep the existing pending/queued safeguards.

---

## SEC-DATA-06 — P3 — Secure-cookie default and HSTS are fail-open; IaC leaves security env vars unmanaged

**Status:** VERIFIED code behavior; production Railway env not verified (did not access `.env`, `.tmp/railway-info.json`, or Railway CLI). If `PUBLIC_URL=https://...` or `COOKIE_SECURE=true` is set as README instructs, cookies are Secure; otherwise they are not.

**Location:**
- `internal/config/config.go:30-43` (`CookieSecure` defaults false unless `PUBLIC_URL` starts with `https://`; `COOKIE_SECURE` unset/empty falls back to that; only explicit `true`/`1` enables)
- `.env.example:2-8` (`HOST=0.0.0.0`; `PUBLIC_URL` and `COOKIE_SECURE` commented out; sample admin password)
- `web/server.go:307-316` (security headers: CSP, nosniff, frame deny, referrer, permissions; **no Strict-Transport-Security**)
- `web/server.go:442-460` (`sessionCookie`/`expiredCookie` use `s.cfg.CookieSecure`, HttpOnly, SameSite=Lax, Path=/)
- `.railway/railway.ts:16-18` (`variables: { managed: false }`; no PUBLIC_URL/COOKIE_SECURE declared; README says set manually)
- `web/worker.go:15-24` (`publicBaseURL` trusts `X-Forwarded-Proto` when PUBLIC_URL empty — also influences pairing `ws_url`)

**Impact / threat scenario:**
- A fresh deployment/re-creation from IaC or a local copy of `.env.example` that omits `PUBLIC_URL`/`COOKIE_SECURE` starts with `Secure` absent on the admin session cookie. If the service is reachable over plain HTTP (e.g., Railway HTTP endpoint before/without enforced redirect, LAN dev on `0.0.0.0`, or an attacker able to force HTTP), a network attacker could capture/replay the admin session cookie (session TTL 7 days) and take over the dashboard. Missing HSTS on HTTPS responses removes browser enforcement against protocol downgrade.
- Because `variables.managed=false` in `.railway.ts`, a rebuilt environment can silently drift from documented security variables; only README instructions (not IaC) enforce them. `X-Forwarded-Proto` trust when PUBLIC_URL is empty could also make pairing response advertise `ws://` to a client if attacker can influence the header (worker release requires wss and blocks cleartext, so impact is low).

**Evidence / repro:**
- `internal/config/config_test.go:15-30` explicitly asserts `CookieSecure` is false with no https PUBLIC_URL; `:32-46` shows https PUBLIC_URL enables it; `:49-67` confirms `COOKIE_SECURE=true` is honored.
- Code inspection of `Dockerfile` (no COOKIE_SECURE/PUBLIC_URL ENV) and `.railway/railway.ts` (`managed: false`). Static only; production env intentionally not read.

**Recommended direction (do NOT implement here):**
- Make production default fail-closed (e.g., require `PUBLIC_URL` or `COOKIE_SECURE` in production, or default `CookieSecure=true` with explicit opt-out for local HTTP), add `Strict-Transport-Security` when serving HTTPS, declare non-secret variables in IaC where possible / document mandatory variables as a deployment check, and avoid deriving pairing URLs from untrusted forwarded headers when `PUBLIC_URL` is unset. Keep `Secure` + `HttpOnly` + `SameSite=Lax` on session and expired cookies.

---

## SEC-DATA-07 — P3 — Pairing code: 40-bit entropy, unsalted SHA-256 at rest, public unthrottled pairing endpoint

**Status:** VERIFIED entropy/hash/no-rate-limit facts; offline-crack exploitation is SUSPECTED (not executed). The pairing code is one-time, 15-minute TTL, atomically consumed, and online brute force of 2^40 over HTTP is impractical; risk is mainly offline cracking if the DB is leaked while a pairing code is active.

**Location:**
- `internal/otp/otp.go:23` (`pairingAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"`, length 32)
- `internal/otp/otp.go:359-373` (8 random bytes mapped `v % 32` → 8 chars × 5 bits = 40 bits; modulo is unbiased because 32 is a power of two); canonical 8-char code formatted `XXXX-XXXX`
- `internal/otp/otp.go:386-389` (`HashPairingCode` = `HashToken(NormalizePairingCode(input))` = unsalted SHA-256)
- `internal/store/devices.go:207-250` (`SetPairingCode` stores hash+expiry; `CompletePairing` atomically matches hash + expiry and rotates token)
- `web/worker.go:44-80` (`POST /api/worker/pair` public; no rate limiting/throttling; returns device token + ws URL)
- `web/handlers_devices.go:20,90-97` (15-minute TTL)

**Impact / threat scenario:**
- If an attacker obtains a DB/backup copy while a pairing code is live (admin just created/re-generated a code), the stored `pairing_code_hash` is unsalted SHA-256 of a 40-bit canonical code. A GPU/CPU offline search over 2^40 candidates is feasible within the 15-minute window (order of minutes on modern GPUs; dependency on hardware) because no server-side pepper is involved.
- Recovering the code lets the attacker call the public pairing endpoint before expiry, receiving a valid device bearer token for that device; a rogue worker can then connect as the device and receive `job_offer` messages containing OTP SMS bodies (interception of OTP codes) and affect device status. It requires prior DB read and an active pairing window, hence P3.
- Online guessing remains infeasible due to 40 bits, and the endpoint returns generic errors; missing rate limiting is still a defense-in-depth gap for public endpoint flooding/DoS and accidental guesses.

**Evidence / repro:**
- Static entropy calculation: 32-symbol alphabet, 8 independent uniform symbols → 32^8 = 2^40. `HashPairingCode` has no secret/HMAC. No rate limiter/semaphore on `handleWorkerPair`.
- Token hashes for paired devices/API keys/sessions are 256-bit random inputs hashed with SHA-256, so they are not practically crackable; only the 40-bit pairing code is weak.

**Recommended direction (do NOT implement here):**
- Hash pairing codes with HMAC using a server-side secret kept outside the DB (or store a high-entropy code/token ≥ 128 bits if QR/display permits), increase pairing-code entropy if UX allows, rate-limit `/api/worker/pair` by IP/device, clear expired pairing hashes, and keep the atomic one-time consume/expiry behavior.

---

## SEC-DATA-08 — P3 — SQLite directory/file permissions and manual backups expose full plaintext DB

**Status:** VERIFIED code-level: DB directory created `0o755`, no `os.Chmod` on DB/WAL files; SQLite creates files with process umask (typically `0644` under default `022`), container runs root. POSIX behavior inferred, not executed on Linux here. Backup procedure in README is plaintext full-DB copy. Manual copy requirement with app stopped is documented; `Store.Close` checkpoint was verified in the temp probe (WAL removed on close).

**Location:**
- `internal/store/store.go:44-51` (`os.MkdirAll(dir, 0o755)`; no permissions hardening)
- `internal/store/store.go:58-64` (SQLite DSN WAL + synchronous=NORMAL; single connection)
- `README.md:263-265` (backup by copying `/data/opencuotp.db` with app stopped or `railway volume files`/SSH; shutdown checkpoints WAL)
- `Dockerfile:11-20` (root runtime, `/data` volume from Railway)
- `.railway/railway.ts:7-14` (500MB volume mounted `/data`; no backup/KMS config)
- `.gitignore:7-10` and `.dockerignore:4` protect local DB from git/context (checked clean currently)

**Impact / threat scenario:**
- On a multi-user host, sidecar container, or shared volume snapshot, `0755` directory / `0644` DB files (typical umask) expose the entire DB — including OTP secret, PII, hashes, session CSRF material — to other local UIDs. In backups, the DB is plaintext and contains secrets + PII; anyone with access to backup storage/volume snapshots reads everything (see SEC-DATA-02). No automated/encrypted backup/restore procedure is defined.
- Not a remote exploit by itself; combines with SEC-DATA-02/05 for data confidentiality.

**Evidence / repro:**
- Static code inspection of `store.go`; temp probe confirmed DB/WAL are created and WAL is checkpointed/removed on `Close` (only `ret.db` remains after close), so documented stopped-app copy is consistent; no permission test on POSIX possible on this Windows host.

**Recommended direction (do NOT implement here):**
- Create DB directory with `0700` and `chmod 0600` on DB/WAL/SHM after open (or tighten umask at startup), run as non-root (SEC-DATA-04), protect volume/backup storage with encryption and least-privilege access, document and periodically test restore; avoid storing backups in world-readable/shared locations. Note that retention alone does not sanitize backups (SEC-DATA-05).

---

## SEC-DATA-09 — P3 — Android worker stores device token and OTP SMS bodies in plaintext local storage

**Status:** VERIFIED code: bearer token is stored in plain `SharedPreferences` in device-protected storage; local SQLite stores full phone number and rendered SMS body (contains OTP code) for accepted/terminal jobs, pruned only after 7 days. Exploitability is SUSPECTED; mitigations exist (release not debuggable, `allowBackup=false`, no cleartext release traffic, FBE/DP storage encryption on modern Android). Design intentionally uses DP storage for direct boot, per docs.

**Location:**
- `android/app/src/main/java/com/opencuotp/worker/data/Prefs.kt:14-18` (device-protected `SharedPreferences`, `MODE_PRIVATE`), `:65-67` (`deviceToken` stored plaintext), `:102-114` (savePairing writes token/ws URL), `:116-124` (clearPairing removes)
- `android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt:24-37` (device-protected SQLite `worker_jobs.db`, WAL), `:98-113` (inserts `phone` and `body` full text), `:285-294` (`prune`: terminal rows retained 7 days; accepted 1 hour; no `secure_delete` configured)
- `android/app/src/main/AndroidManifest.xml:20-27` (`allowBackup=false`, `usesCleartextTraffic=false` release), `:41-59` (service/receiver not exported), `android/app/src/debug/AndroidManifest.xml:4-6` (cleartext allowed debug only)
- `android/.../service/WorkerLog.kt:8-36` (in-memory log only, max 120 lines), phone masking in `WorkerService.kt:570,596,705-707`

**Impact / threat scenario:**
- A stolen/rooted phone, forensic image, rooted ADB shell, or a debug-signed/debug build on the same device can read `worker_jobs.db` (full recipient phone + SMS body/OTP code for recent jobs) and `opencuotp_worker.xml` (long-lived device bearer token). With the token, an attacker can connect as the worker, receive `job_offer` payloads (including OTP codes) for future jobs, and impersonate the device until revoked/re-paired. OTP codes expire quickly, but the token is long-lived and device-protected storage is available before first unlock by design.
- Release build is not debuggable and `allowBackup=false`, so ordinary ADB backup/run-as cannot read it; this is a defense-in-depth/local-threat finding rather than a remote vulnerability. `JobStore.prune` deletes rows logically; SQLite may retain remnants similarly to SEC-DATA-05.

**Evidence / repro:**
- Static inspection of `Prefs.kt`, `JobStore.kt`, manifests, and privacy grep; no device interaction performed. Worker logs use `maskPhone` and do not log SMS body/token (`WorkerService.kt:570,596`, `MainActivity.kt` logs only status/name).

**Recommended direction (do NOT implement here):**
- Minimize local retention: prune terminal job rows/body sooner (or store only one-way hash/last4 after send; body only needed until committed/sent), avoid storing full SMS bodies when possible, enable SQLite `secure_delete`, and consider encrypting token/body with Android Keystore (or document residual risk for direct-boot DP storage), clear job DB on unpair/revoke, and keep release signing/debuggable protections (see SEC-DATA-10).

---

## SEC-DATA-10 — P3 — Release APK silently falls back to debug signing; CI lint fail-open

**Status:** VERIFIED by code inspection and CI workflow. Local `android/keystore.properties` exists (ignored, contents not opened), so a real local release sign is likely; CI builds without keystore.

**Location:**
- `android/app/build.gradle.kts:26-46`: release signing config created only if `rootProject.file("keystore.properties")` exists; `else { signingConfig = signingConfigs.getByName("debug") }` at `:43-45`
- `android/app/build.gradle.kts:54-56`: `lint { abortOnError = false }`
- `.github/workflows/ci.yml:64-69`: CI runs `testDebugUnitTest`, `lintDebug`, `assembleRelease` with no keystore secrets/properties; `assembleRelease` therefore succeeds using the public AOSP debug key (or an unsigned/debug-sign path)
- `README.md:228-229`: release signing uses ignored `android/keystore/opencuotp-release.jks` + `keystore.properties`

**Impact / threat scenario:**
- A release artifact built without the keystore (CI artifacts or a developer machine missing `keystore.properties`) is signed with the well-known AOSP debug key. If such an APK is installed on a worker phone (new install or user sideload), its update signing identity is public: anyone can sign a malicious APK with the same package name and debug key and deliver it as an “update” (subject to Android install prompts/verification). With the real keystore, an attacker cannot update existing legitimately-signed installs, so impact depends on distributing a fallback-signed build. CI asserting a debug-signed APK as “release” normalizes this risk.
- `abortOnError=false` means `./gradlew lint` in CI can pass even when lint finds security/correctness defects, weakening the CI gate.

**Evidence / repro:**
- Code path shown above; CI has no step creating `android/keystore.properties` or injecting keystore secrets. `lintDebug` exits success regardless of lint errors due to `abortOnError=false`.
- No Android build executed here (read-only audit); no keystore contents inspected.

**Recommended direction (do NOT implement here):**
- Fail closed: if release signing config is absent, fail `assembleRelease` (or explicitly produce an unsigned artifact that cannot be mistaken for installable release); inject keystore via CI secrets only for protected release jobs, verify certificate fingerprint in CI/release checklist, keep keystore backed up offline; set `abortOnError=true` for security-relevant lint or triage baseline explicitly.

---

## SEC-DATA-11 — P3 — Supply-chain and CI hardening gaps (no offline vuln confirmation)

**Status:** VERIFIED gaps by file inspection; no known CVE confirmed because no network/vulnerability scanner was used (`govulncheck` not installed; offline no advisory DB). `go mod verify` passed and lockfiles/integrity present.

**Location:**
- `.github/workflows/ci.yml:8-9` (`permissions: contents: read` — good); `:20-21` `actions/checkout@v4`, `:47-48` `actions/setup-go@v5`, `actions/setup-java@v5` are tag-pinned, not commit-SHA pinned
- `android/gradle/wrapper/gradle-wrapper.properties:1-7`: no `distributionSha256Sum`; `distributionUrl` is HTTPS `gradle-9.5.0-all.zip`; `validateDistributionUrl=true` only validates URL, not checksum
- `Dockerfile:3,11`: `golang:1.26-alpine`, `alpine:3.22` floating tags (no digest pin); `go.mod` pins Go 1.26.3 but Docker build stage tag may float across 1.26.x
- `.github/workflows/ci.yml:33-38`: go vet/test/build; no `govulncheck`/SAST/dependency audit; no `npm audit`; Android block has no dependency review; no Dependabot/secret-scan workflow in `.github/` (only `ci.yml`)
- `go.mod:5-20`: all `require` entries marked `// indirect` despite direct imports (`godotenv`, `gorilla/websocket`, `modernc.org/sqlite`, `skip2/go-qrcode`, `golang.org/x/crypto`), so `go mod tidy` hygiene is off
- `android/app/build.gradle.kts:65-75`: older pinned Android libs (`okhttp 4.12.0`, `zxing-android-embedded 4.3.0`, `material 1.12.0`, `appcompat 1.7.0`, `core-ktx 1.15.0`); no dependency verification/lock strategy
- `package.json:3` uses `"railway": "^3.26.0"`; `package-lock.json` v3 pins 3.26.0 with npm integrity hashes (checked good, only 3 packages); no CI npm audit/install
- `.dockerignore` excludes `.env`, `.env.*`, `.tmp`, `android`, `data`, `.git`, node_modules, `.railway`, package files (good for main secrets) but misses generic `*.db`, `*.db-wal`, `*.db-shm`, `*.jks`, `*.keystore`, `*.log`, `docs/`; Docker build stage `COPY . .` sends all non-ignored context (currently no root-level DB/keystore/secret files found; `docs/` screenshots/logs are included in build context). `.gitignore` ignores expected local secrets/artifacts; current untracked ignored files include `.env`, `.tmp/`, `android/keystore/`, `data/...` (paths only; contents not read).

**Impact / threat scenario:**
- Mutable GitHub Action tags and unpinned Docker base tags/Gradle distribution are supply-chain trust points: compromise/tag-move or upstream image change can inject code into CI/builds; missing checksum means wrapper download relies on TLS/registry integrity only. Missing automated vulnerability/secret scanning allows known vulnerable or credential-leaking changes to land unnoticed. Floating base tags reduce reproducibility of the production image. These are hardening/process risks (P3), not currently demonstrated exploit.

**Evidence / repro:**
- `go mod verify` → `all modules verified`; `go list -m all` shows current module set; `govulncheck` not found (no offline scan). `package-lock.json` entries have `resolved` + `integrity` (sha512) for railway 3.26.0/graphql 16.16.0/@graphql-typed-document-node 3.3.0; no install scripts seen. CI workflow permissions read-only and no `pull_request_target`/secrets (good). Static inspection; no CI run/network audit.

**Recommended direction (do NOT implement here):**
- Pin actions to full commit SHAs (Dependabot/Renovate), add `distributionSha256Sum` for Gradle wrapper, pin Docker base images by digest and add `go mod verify`/`govulncheck` + `npm audit`/Gradle dependency-check/`gitleaks` in CI, enable Dependabot/secret scanning, run `go mod tidy`, and extend `.dockerignore` with generic secret/DB/artifact patterns (`*.db*`, `*.jks`, `*.keystore`, `*.log`, `docs/`) or build from a filtered context. Keep lockfiles/integrity verification and read-only CI permissions.

---

## Checked-clean coverage (no additional material issues found)

- **OTP cryptography (`internal/otp/otp.go`):**
  - Code generation uses `crypto/rand` with rejection sampling (`limit=250`, uniform 0–9 digits); validates 4–8 digits.
  - AES-256-GCM (`SealCode`/`OpenCode`) uses a fresh 12-byte random nonce per encryption via `crypto/rand`, request-ID AAD binding, base64 raw encoding, length check on open; no nonce reuse found.
  - HMAC-SHA256 key and AES key derive from the 32-byte per-install secret with separate domain labels (`otp-hmac-v1`, `otp-seal-v1`); request binding via NUL separator; `ConstantTimeEqual` uses `hmac.Equal`.
  - API/device/session tokens use 32 random bytes (256-bit) + SHA-256 at rest; CSRF tokens 24 random bytes; IDs 12 random bytes (96-bit); reveal tokens 96-bit, admin/kind/target bound, one-time, 15-min expiry, no-store cache.
  - Pairing code generation maps each random byte mod 32 (power-of-two alphabet size, no modulo bias); entropy weakness documented above, not a bias bug.
  - Phone normalization/prefix validation/template GSM-7 validation checked; no obvious injection/path issues in these pure helpers.
- **Admin/auth/secret handling:**
  - First admin creation fails closed when `ADMIN_PASSWORD` is empty/short; existing admin is not overwritten by env; bcrypt used with default cost; password change requires current password and revokes all sessions; session tokens hashed at rest; logout deletes session; expired sessions rejected/deleted; CSRF enforced on admin POSTs with constant-time compare; session cookie `HttpOnly`, `SameSite=Lax`, `Secure` conditional (see finding).
  - API keys shown once via one-time `revealStore` (POST-redirect-GET), no query logging, `Cache-Control: no-store`; API key rotation invalidates old hash immediately; device revoke clears `token_hash`/pairing hash and disconnects; pairing token rotated on re-pair; device WS auth hashes bearer token.
  - Secrets not logged in Go/Android: grep of all `slog.*`/Kotlin logs shows paths/IDs/status only; SMS body comment “never logged”; Android WorkerLog keeps only in-memory 120 lines and masks phone in job logs; logs detail/phone display is admin-authenticated only (admin UI intentionally shows recipient/reference/idempotency key; no OTP code/ciphertext/hash displayed).
- **SQLite queries/retention semantics:**
  - Parameterized SQL throughout (no string-interpolated user values found; dynamic column clauses are fixed internal identifiers).
  - `foreign_keys=1`, WAL, busy_timeout set; `PurgeOldOTPRequests`/`DeleteOTPRequest` protect pending requests and queued jobs and cascade jobs/attempts (existing tests + probe); `ExpireStale` clears `code_ciphertext` on terminal transitions; `MarkJobSent`/verify clear ciphertext; retention defaults to 90, negative/invalid falls back 90, `0` disables; Docker sets 90; startup/every-6h purge wired in `main.go`/`manager.go`.
  - Backup documentation requires stopped app; `Store.Close` removes WAL in probe (consistent), no production backup files present in repo.
- **Config/deployment/repository hygiene:**
  - `.env`, `.env.*` (except `.env.example`), `.tmp/`, `data/`, `*.db*`, `android/keystore/`, `android/keystore.properties`, `*.jks`, `*.keystore`, build dirs, node_modules are ignored (paths verified with `git check-ignore`); local `.env`, `.tmp`, keystore exist but were never tracked; `git log` for those paths empty. No `.env`, keystore, `.db`, or private-key/API-key literal found in reachable history; `.tmp/pool.test.exe` history finding is the exception for PII (documented above).
  - `.dockerignore` excludes main secret/artifact paths; Docker multi-stage final image copies only the static binary (no build toolchain/source in final stage); CGO disabled + trimpath; app handles SIGTERM cleanly and closes DB.
  - Railway IaC contains no secrets; `variables: {managed:false}` noted; no hardcoded credentials in repo source/docs; `.env.example` default credential finding documented above.
  - CI has top-level read-only permissions, no `pull_request_target`, no repository secrets printed, no upload of artifacts from untrusted PR; `go test`/`vet`/gofmt/build and Android unit/lint/assemble run (hardening gaps in SEC-DATA-11).
  - `go.sum` present and `go mod verify` passes; `package-lock.json` v3 with sha512 integrity for all entries; registry HTTPS; no install scripts.
- **Android release/runtime protections:**
  - Main manifest `allowBackup=false`, `usesCleartextTraffic=false`; debug manifest allows cleartext only for debug variant; release UI rejects `http://` base URLs; no custom TrustManager/HostnameVerifier/certificate bypass found; UI auth header uses Bearer token retrieved from local prefs only on socket; worker logs mask phone and omit SMS body/token; service/SMS receiver `exported=false`; BootReceiver exported for system boot broadcasts only; `Prefs`/`JobStore` local storage finding documented above; Android dependencies/CI gaps documented above.

## Could not verify offline / limitations

- **Production environment:** Did not read `.env`, `.tmp/railway-info.json`, keystore, or call Railway CLI/production; production env values (`PUBLIC_URL`, `COOKIE_SECURE`, `ADMIN_PASSWORD`, `RETENTION_DAYS`), volume permissions/encryption, actual backups, and live DB content/ops were not inspected. `.env` presence and size were noted for ignored-file hygiene only.
- **Repository visibility/forks:** Git remote is `https://github.com/Rolandoepdw/open_cuotp.git`; did not query GitHub API/network to confirm public visibility, forks, or whether old blobs were purged server-side/cached. Historical blob presence is verified locally; public exposure is SUSPECTED offline.
- **Dependency vulnerabilities:** No `govulncheck` binary installed; no network advisory lookup or `npm audit` executed. Versions/integrity verified locally; known-vulnerable status not confirmed offline. Android dependencies appear older but no CVE is asserted without an advisory source.
- **Platform-specific permissions/behavior:** POSIX DB file mode/umask inference not runtime-tested on Linux/Windows host; container/root and Docker image not built/run; Android APK not built/installed/tested on device; Android DP/FBE encryption behavior and Keystore hardening options not empirically tested.
- **History/PII scope:** History scan regex-based for phone-like tokens, `ocp_live_`/`ocp_dev_` tokens and private-key markers; binary blobs >25MB skipped (`.tmp/pool.test.exe` 18MB scanned); did not OCR tracked PNG screenshots for embedded PII, and did not display any candidate secret/phone values.

## Probe artifact

- Findings file: `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-data-findings.md`
- Temp probe test only: `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-data\repo\internal\store\sec_probe_test.go` (`TestSecProbeAtRestAndRetention`) in a `git archive HEAD` copy; synthetic values only. This audit made no modifications to the original repo; at the end `git status` showed only an untracked `docs/audits/2027-01-01/` directory that appeared during the audit from another process (not created or touched by this audit).
