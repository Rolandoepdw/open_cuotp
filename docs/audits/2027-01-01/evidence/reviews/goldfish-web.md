# OpenCuOTP — Security audit: backend / web domain (SEC-WEB)

- **Repo:** `C:\Rolando\AProjects\open_cuotp` — HEAD `476c5df` (working tree inspected read-only, not modified)
- **Audit date:** 2027-01-01
- **Scope:** backend/web security only — admin authn/authz, sessions/cookies, CSRF, login rate limiting/lockout (incl. reverse-proxy peer address), password change/bootstrap, API authn/authz/IDOR (app scoping), OTP verify abuse, worker pairing/WS auth/Origin/message validation/token handling, headers/CSP/XSS/template injection/open redirect, input validation/JSON/body limits/DoS, error leakage/sensitive logging, HTTP method/path handling, static serving, `/healthz`. Business-logic findings from the earlier audit are not repeated.
- **Method:** full read of `web/*.go`, `web/templates/*.html`, `web/static/js/app.js`, `internal/pool/{manager,hub,protocol}.go`, `internal/store/{admins,devices,store,settings,apps,otp_jobs,queries}.go`, `internal/otp/otp.go`, `internal/service/service.go`, `cmd/opencuotp/main.go`, `internal/config/config.go`, `Dockerfile`, plus targeted probe tests in a temp copy.
- **Baseline:** in temp copy `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-web` (Go files copied, no `.env`/`.tmp`/keystore), `go test -count=1 ./...` was green before probes (config, otp, pool, service, store, web all `ok`).
- **Probe tests:** `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-web\web\sec_probe_test.go` (new tests `TestSecProbe*`). Full probe log: `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-web-probes.log`. All probes passed (i.e., reproduced the reported behaviors / confirmed clean checks). No production touched, no SMS, no real secrets read.

## Summary

| ID | Severity | Status | Title |
|---|---|---|---|
| SEC-WEB-01 | P2 | VERIFIED | Login limiter keyed on TCP peer collapses all clients behind the reverse proxy into one bucket → anonymous global admin lockout (including correct password) |
| SEC-WEB-02 | P3 | VERIFIED | `/login` parses up to 10 MiB form bodies before the rate-limit check and without `MaxBytesReader` → unauthenticated memory/CPU DoS amplifier that the limiter does not gate |
| SEC-WEB-03 | P3 | VERIFIED | No rate limiting on unauthenticated DB-backed endpoints (`POST /api/worker/pair`, API auth lookups) on a single-connection SQLite store → unauthenticated write/read amplification DoS; pairing attempts unthrottled |
| SEC-WEB-04 | P3 | VERIFIED | Missing `Strict-Transport-Security` header on the HTTPS admin service |

No P0/P1 issues were found in this domain. Admin session handling, CSRF, app scoping, XSS escaping/CSP, secrets handling, worker WS authentication/ownership checks, and input validation are otherwise in good shape (see checked-clean coverage).

---

## SEC-WEB-01 — P2 — VERIFIED — Login lockout collapses to a single proxy IP bucket behind Railway (anonymous admin lockout DoS)

**Files/lines:**
- `web/auth.go:16-24` (`clientIP` uses only `r.RemoteAddr`)
- `web/auth.go:37-51` (`key := clientIP(r)`; `s.login.reserve(key)` before credential check; 429 on limit)
- `web/server.go:469-509` (`loginWindow = 10m`, `loginMaxFails = 8`, per-key slice; `reserve` returns false while `len(kept) >= 8`)
- Deployment context: `Dockerfile` (binary listens plain HTTP on 8080; no TLS), `docs/design/opencuotp-v1.md:202-208` (`Railway … HTTPS/WSS automatic`, i.e., TLS is terminated by an upstream L7 proxy), `README.md:248-259` (Railway deployment).

**Threat scenario / impact:**
The login limiter is keyed by the TCP peer address (`RemoteAddr`). In production Railway terminates HTTPS and proxies to the Go process, so all external clients arrive with the same proxy peer address (or a small pool of proxy addresses). An unauthenticated internet attacker sends 8 `POST /login` requests with a wrong password (rotating `X-Forwarded-For` does not help — it is intentionally ignored, which is good against the older bypass, but also means the attacker cannot be distinguished from the admin). The single bucket is then full: the legitimate admin's next login with the **correct** password receives HTTP 429 "Demasiados intentos fallidos" for the rest of the 10-minute window. Repeating 8 requests every ~10 minutes keeps the admin locked out indefinitely. The admin's existing dashboard session (7 days) still works, but after logout/expiry or on a new device the admin cannot log in — including during an incident when they need to flip the kill switch, pause/revoke a phone, or rotate an API key. This is a purely anonymous availability attack (no credentials required). Attack traffic is tiny (8 requests per 10 minutes).

Note: the previous fix that stopped trusting arbitrary `X-Forwarded-For` is verified still in place (rotating XFF in the probe still counts against the same bucket). The residual issue is that `RemoteAddr` behind an L7 proxy is the proxy, not the client.

**Probe / evidence:**
`web/sec_probe_test.go` — `TestSecProbeLoginLockoutSharedPeer` (temp copy). It uses the real `Server.Handler()` and sets `req.RemoteAddr` to model direct peers vs a shared proxy peer:
- Control (distinct peer IPs): 8 failures from `198.51.100.7:4000` → all 401; then login with correct password from `203.0.113.9:5000` → **303** (success).
- Proxy (both clients at `10.0.0.5:44321`, attacker rotates `X-Forwarded-For`): 8 failures (401 each) → admin login with correct password and distinct `X-Forwarded-For: 203.0.113.77` → **429**.

Output (`sec-web-probes.log`):
```
control (distinct peer IPs): admin login after attacker failures -> 303
proxy (shared peer 10.0.0.5:44321): 8 attacker failures (rotating XFF) -> admin correct-password login status=429
--- PASS: TestSecProbeLoginLockoutSharedPeer (1.03s)
```
Command: `go test -count=1 -v -run TestSecProbeLoginLockoutSharedPeer ./web` in the temp copy.

**Recommended direction (do not implement here):**
- Derive the client IP from the forwarding header only when the TCP peer is a configured trusted proxy (e.g., `TRUSTED_PROXY` CIDRs / rightmost untrusted hop parsing); on Railway this is the platform-provided `X-Forwarded-For` chain. Do **not** revert to trusting arbitrary client-supplied `X-Forwarded-For`.
- Consider keying per real client IP + username, and prefer progressive delay/backoff or throttling that does not let an anonymous third party hard-block a valid admin login from a different real IP. Ensure an existing authenticated session remains usable, and that the limiter state is not trivially reset/re-locked by the attacker after expiry.
- Keep the existing atomic `reserve` semantics and successful-login `reset`.

---

## SEC-WEB-02 — P3 — VERIFIED — `/login` parses up to 10 MiB form bodies before the limiter and without a body cap

**Files/lines:**
- `web/auth.go:37-51`: `r.ParseForm()` is line 38; `s.login.reserve(key)` is line 47 (limiter check happens after parsing).
- `web/server.go:526-537`: `decodeJSON` caps API JSON bodies at 64 KiB; there is no equivalent `http.MaxBytesReader` on `/login`.
- `cmd/opencuotp/main.go:79-86`: server read/write timeouts configured; no per-route body cap.
- Go's `Request.ParseForm` has a built-in `maxFormSize` of 10 MiB for `application/x-www-form-urlencoded`; it reads up to 10 MiB + 1 byte into memory before returning/erroring.

**Threat scenario / impact:**
`POST /login` is unauthenticated and public. Because `ParseForm` runs first, every request forces the server to read/allocate up to ~10 MiB even when the source is already rate-limited (the 429 path still parses the entire form first). An attacker can open many concurrent requests with large urlencoded bodies; the limiter does not stop the allocation, and each request still consumes memory/CPU/bandwidth. Over-sized (>10 MiB) bodies return 400 but also consume 10 MiB + 1 byte of read/allocation and do **not** consume a limiter reservation, so they can be repeated without ever being throttled. The built-in Go 30 s `ReadTimeout` caps slow-trickle duration per connection, but not concurrent allocation volume. This is an availability amplifier, not a compromise; rated P3.

**Probe / evidence:**
`TestSecProbeLoginParseBeforeLimiter` (temp copy):
- Exhaust limiter with 8 wrong logins from peer `10.0.0.9:5555`; then POST a 9,437,218-byte urlencoded body from the same peer with a counting reader: response is 429, but all 9,437,218 body bytes were consumed before the 429 (`elapsed=18.7ms` local).
- From a fresh peer, POST an 11,534,340-byte body: response 400, body read was 10,485,761 bytes (10 MiB + 1, Go's ParseForm cap); the next normal login from that peer still returned 401 (no limiter reservation consumed by the big request).

Output (`sec-web-probes.log`):
```
locked peer POST /login (9437218 byte body): status=429, body bytes consumed=9437218, elapsed=18.6929ms
fresh peer POST /login (11534340 byte body): status=400, body bytes consumed=10485761
fresh peer after oversized body: first normal wrong login -> 401 (no limiter reservation consumed by 11 MiB body)
```
Command: `go test -count=1 -v -run TestSecProbeLoginParseBeforeLimiter ./web`.

**Recommended direction:**
- Wrap `/login` (and any unauthenticated form endpoint) with `http.MaxBytesReader` at a small limit (e.g., a few KiB) before `ParseForm`; return 400/413 on overflow.
- Run the limiter check (keyed on the resolved client IP per SEC-WEB-01) before parsing the body, or at least reject early when blocked, so the already-locked path does no body work.
- Optionally reject obviously oversized `Content-Length` before reading.

---

## SEC-WEB-03 — P3 — VERIFIED — Unauthenticated DB-backed endpoints have no rate limiting (pairing, API key lookup) on single-connection SQLite

**Files/lines:**
- `web/worker.go:44-80`: `handleWorkerPair` — no rate limiter; every request (even invalid code) reaches `s.st.CompletePairing` (`internal/store/devices.go:236-251`), which executes an `UPDATE devices … WHERE pairing_code_hash = ? AND pairing_expires_at > ?` (write transaction on the single DB connection even when 0 rows match).
- `web/api.go:15-39`: `apiAuth` — every request with `X-API-Key` performs `GetAppByKeyHash` (SQLite read) even for invalid keys; no rate limit on `/v1/otp/send`, `/v1/otp/verify`, `/v1/otp/requests/{id}` auth failures.
- `web/worker.go:82-107` + `internal/store/devices.go:254-259`: every invalid WS Bearer token also does a DB lookup, no throttle.
- `internal/store/store.go:64`: `db.SetMaxOpenConns(1)` — all DB work is serialized through one connection.
- `internal/otp/otp.go:23,359-373`: pairing code is 8 chars from a 32-char alphabet (40 bits), TTL 15 min (`web/handlers_devices.go:20`), single-use atomic consume (verified clean separately).
- `internal/pool/manager.go:218-256`, `internal/pool/hub.go:75-91`: authenticated worker WS has a 64 KiB frame limit but no per-connection message-rate limit; spamming `heartbeat` does `ApplyTelemetry` DB writes and spamming `job_delivered`/`job_delivery_failed` spawns goroutines (`go m.applyDelivery`).

**Threat scenario / impact:**
The service URL is public (documented in README/design). An unauthenticated attacker can flood `POST /api/worker/pair` with bogus codes; each request triggers a SQLite write statement, and with `MaxOpenConns(1)` a sustained flood starves dashboard reads, OTP API operations, and worker telemetry heartbeats (availability impact). `apiAuth` lookups and invalid WS handshakes similarly amplify against the single connection. There is no app-level attempt throttle on pairing either. Important caveat on guessing: the 40-bit pairing code with 15-minute expiry makes online brute force infeasible in practice (even at thousands of requests/second the 15-minute window is far too short), so this is primarily a resource-exhaustion/defense-in-depth gap, not a realistic takeover via code guessing. Rated P3. A paired-device token holder could also spam WS telemetry/job frames (requires a valid device token, so lower priority).

**Probe / evidence:**
`TestSecProbePublicEndpointsNoRateLimit` (temp copy): 50 invalid `POST /api/worker/pair` requests with rotating `X-Forwarded-For` → all 400, no 429; 50 requests to `/v1/otp/requests/otp_probe` with invalid API keys → all 401, no 429:
```
50 invalid POST /api/worker/pair: status histogram=map[400:50] elapsed=31.4913ms
50 invalid GET /v1/otp/requests/otp_probe: status histogram=map[401:50] elapsed=29.0163ms
```
Command: `go test -count=1 -v -run TestSecProbePublicEndpointsNoRateLimit ./web`.

**Recommended direction:**
- Add per-real-client-IP rate limiting/token buckets to `POST /api/worker/pair` (and exponential failure backoff), and to invalid API-key / invalid device-token authentication failures (or a global inexpensive pre-auth limiter).
- Consider avoiding a DB write on definite pairing miss (e.g., throttled lookup first, atomic conditional consume update after), or at minimum ensure floods are shed before hitting the single SQLite connection.
- Add a per-connection message-rate cap on the worker WS (e.g., heartbeat/telemetry and job-event counts) and bounded worker handlers.
- Keep 40-bit pairing code length or increase it; single-use + 15 min expiry is already reasonable.

---

## SEC-WEB-04 — P3 — VERIFIED — Missing `Strict-Transport-Security` header

**Files/lines:**
- `web/server.go:307-317` (`securityHeaders`: sets `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`, `Content-Security-Policy`; no `Strict-Transport-Security`).
- `web/server.go:442-453` (`sessionCookie` has `Secure: s.cfg.CookieSecure`; default derived from `PUBLIC_URL` https in `internal/config/config.go:39-43`; production README sets `COOKIE_SECURE=true`).

**Threat scenario / impact:**
The production service is HTTPS/WSS via Railway, but responses carry no HSTS. If an admin ever navigates to `http://` or is exposed to an SSL-stripping/MITM attacker able to intercept the first request, the browser is not pinned to HTTPS for future requests. The session cookie is `Secure` (so not sent over HTTP), which limits session theft; the main residual exposure is the login password/API interactions on a downgraded connection if the platform/edge does not force HTTPS. Minor hardening gap, rated P3.

**Probe / evidence:**
`TestSecProbeHeadersStaticHealth` (temp copy):
```
GET /login header Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'
GET /login header X-Content-Type-Options: nosniff
GET /login header X-Frame-Options: DENY
GET /login header Referrer-Policy: same-origin
GET /login header Permissions-Policy: camera=(), microphone=(), geolocation=()
GET /login header Cache-Control: no-store
GET /login header Strict-Transport-Security: <absent>
```
Command: `go test -count=1 -v -run TestSecProbeHeadersStaticHealth ./web`.

**Recommended direction:**
- Send `Strict-Transport-Security: max-age=31536000; includeSubDomains` (start without `preload` unless intended) on HTTPS responses, e.g., when `CookieSecure`/HTTPS deployment is configured, and ensure the platform redirects HTTP to HTTPS. This is a header-only direction; do not implement in this audit session.

---

## Checked-clean coverage (current code, HEAD 476c5df)

### Admin authentication, sessions, cookies, password/bootstrap
- **Bootstrap:** `internal/store/admins.go:39-65` — first admin created only when `admins` table is empty; username normalized; requires `ADMIN_PASSWORD` `len >= 8`; missing/short password fails startup (`cmd/opencuotp/main.go:51-56`). Existing admin is never overwritten by env changes. No default password.
- **Password storage/check:** bcrypt (`DefaultCost`), `AuthenticateAdmin` generic `ErrInvalidCredentials` on unknown user or wrong password (`admins.go:68-83`); login page shows identical message for unknown user vs wrong password (`web/auth.go:53-56`).
- **Login timing (minor, not a finding):** bcrypt only runs for an existing username, so timing differs between unknown user and wrong password; single-admin deployment with documented default username `admin` makes enumeration low value. Noted only.
- **Sessions:** `CreateSession` generates 256-bit token (`otp.go:341-348`), stores only SHA-256 hash + 192-bit CSRF token; 7-day expiry (`auth.go:14`), expired sessions deleted on lookup (`admins.go:145-148`) and on new login (`admins.go:118`); `GetSession` joins admin; token cookie `ocu_session` is `HttpOnly`, `SameSite=Lax`, `Secure` from `CookieSecure` (default true when `PUBLIC_URL` is https), `Path=/`, explicit Expires/MaxAge (`server.go:442-453`).
- **Logout:** `POST /logout` requires admin + CSRF; deletes session row and expires cookie (`auth.go:76-82`); existing test covers logout (`web_test.go:549-560`).
- **Password change:** requires admin + CSRF; verifies current password against session's admin; minimum length 8; bcrypt; **deletes all sessions for the admin** (`admins.go:86-105`); clears cookie and forces re-login. Existing test `TestLoginRateLimitAndPasswordChange` passes (old session dead, old password rejected, new password authenticates).
- **Login limiter atomicity:** `loginLimiter.reserve` checks/prunes/appends under one mutex before `AuthenticateAdmin`; existing `TestLoginLimiterReservationIsAtomic` passes (40 concurrent → exactly 8 admitted). `X-Forwarded-For` is ignored (verified in SEC-WEB-01 probe: rotating XFF on the same peer stays counted).
- **No open redirect:** login redirects to fixed `/`; admin redirects use hardcoded paths/IDs; `withFlash` URL-encodes query values (`server.go:282-303`).
- **No CSRF on `/login`:** acceptable for a single-admin, no-registration system (login-CSRF has no attacker account to force).

### Authorization / IDOR / API scoping
- Every admin route in `web/server.go:146-189` is wrapped in `requireAdmin`; every admin state-changing route is wrapped in `requireCSRF` (18 routes; probe `TestSecProbeAllAdminPostsRequireCSRF` returned 403 for all with a bad `_csrf` token). Public routes are only `/healthz`, `/static/`, `GET|POST /login`, `POST /api/worker/pair`, `GET /ws/worker` (Bearer), and `/v1/*` (API key).
- No state-changing GET admin routes; the only GET side effect is consuming a one-time `reveal` token, bound to adminID + kind + targetID + 15 min expiry and single-use (`server.go:55-84`).
- **API app scoping verified empirically** (`TestSecProbeAppScoping`): App B `GET /v1/otp/requests/{appA_request}` → 404 `request_not_found`; App B `POST /v1/otp/verify` on App A request → 404; App A own request → 200/400 as expected; `GetOTPByIdempotencyKey(appB, appA_key)` → `ErrNotFound`. Code refs: `internal/store/otp_jobs.go:147-166`, `internal/service/service.go:394,470`, unique index `UNIQUE (app_id, idempotency_key)` (`migrations/0001_init.sql:128`).
- `apiAuth` (`web/api.go:15-39`): missing key 401, unknown key 401, inactive app 403; lookup by SHA-256 hash (`GetAppByKeyHash`); API key 256-bit random with `ocp_live_` prefix (`otp.go:318-328`), only hash stored, old key stops working after rotation (hash replaced).
- Single admin, no multi-tenant admin IDOR surface.

### CSRF
- Token per session (192-bit random, `otp.go:350-357`); compared with `subtle.ConstantTimeCompare` against header `X-CSRF-Token` or form `_csrf` (`server.go:418-440`); `SameSite=Lax` cookie adds defense.
- All POST admin forms in templates include hidden `_csrf` (verified by grep across `web/templates/*.html`); `layout.html:11` also supplies `hx-headers` with the token; all HTMX requests are GET only.
- Probe verified all 18 admin POST routes reject missing/bad CSRF with 403.

### XSS, CSP, template injection
- Go `html/template` contextual auto-escaping throughout templates; no `template.HTML`/`template.JS`/`template.CSS`; only `template.URL` is the server-generated QR PNG data URI (`handlers_devices.go:150`, payload from `qrcode.Encode` of server-built JSON, not user text).
- `app.js` has no `eval`/`document.write`; user/API-derived strings are not inserted via `innerHTML`; the only `innerHTML` restore uses the button's own server-rendered original markup.
- Probe `TestSecProbeXSSEscaping` confirmed app name `<img src=x onerror=alert(1)>`, log reference `<script>alert(1)</script>`, and reflected login username all render HTML-escaped (`&lt;…&gt;`) in `/apps`, `/logs/{id}`, `/login`.
- CSP (`server.go:314`): `script-src 'self'` with no inline scripts (only `/static/vendor/htmx.min.js` and `/static/js/app.js`, both `defer` external); `style-src 'self' 'unsafe-inline'` is needed for bar-width inline styles and does not enable script execution; `object-src` covered by `default-src 'self'`; `base-uri 'self'`, `frame-ancestors 'none'`, `form-action 'self'` present; `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: same-origin`, `Permissions-Policy` present; `Cache-Control: no-store` on rendered HTML and JSON (probe).
- No user-controlled template names; templates parsed from embedded FS only.

### Secrets / token handling / logging
- API keys and device tokens: 256-bit random, only SHA-256 hash at rest; plaintext returned once; pairing code 40-bit random from 32-char alphabet, hashed at rest, normalized, single-use atomic consume with expiry (`devices.go:236-251`, existing store/web tests), 15-minute TTL.
- Secret reveal store: one-time token (`rv_` + 96-bit), 15 min expiry, bound to adminID/kind/targetID, deleted on GET; reload does not re-show API key/pairing code (existing `TestAuditPRGOneTimeSecrets`, `web_test.go:218-264`).
- Revoke device clears token_hash + pairing fields and closes socket (`devices.go:195-205`, `handlers_devices.go:366-378`); paused device excluded from candidate selection; revoked token rejected 403 in `handleWorkerWS` (`worker.go:102-105`).
- Logging: `requestLog` logs method, path, status, ms only; explicitly skips `/static/`, `/ws/`, `/healthz` and never logs query strings (`server.go:345-357`). No headers/bodies/tokens/passwords/OTP bodies logged anywhere inspected. API errors are generic (`writeSvcError` only logs code/status for 5xx); worker invalid JSON logs device_id + decoder error only; startup logs DB path/public URL, no secrets. `writeJSON` sets `Cache-Control: no-store` (verified on `/healthz`; render sets no-store).

### Worker pairing / WebSocket gateway
- **Auth:** WS upgrade requires `Authorization: Bearer <device_token>` resolved by hash before upgrading (`worker.go:82-107`); missing/invalid → 401 JSON, revoked → 403; body/header not logged.
- **Origin:** `pool/hub.go:13-19` `CheckOrigin` returns true, but authentication is a custom `Authorization` header, not cookie/query; browser JS cannot set `Authorization` on a WebSocket handshake and there is no cookie/query-token fallback, so cross-site WebSocket hijacking does not apply. No CSRF requirement for the worker gateway.
- **Pairing endpoint:** JSON 8 KiB cap, `DisallowUnknownFields`, trailing-token EOF check (`worker.go:45-56`); empty/unknown/expired code returns the same generic 400 message; complete/rotate atomically consumes the code and switches token in one conditional UPDATE; previous socket closed (`worker.go:72`); response includes `ws_url` derived from `PUBLIC_URL` (production set; if unset falls back to request Host/X-Forwarded-Proto — minor local/dev caveat only).
- **Message validation / ownership:** WS read limit 64 KiB (`hub.go:82`); messages are JSON-decoded into a fixed struct; strings sanitized/truncated where persisted; unknown types ignored. Cross-device event spoofing is blocked: `routeWaiter` requires matching waiter `deviceID` (`manager.go:198-216`), `handleUnrouted` checks `attempt.DeviceID == deviceID` (`manager.go:678-680`), `applyDelivery` checks `attempt.DeviceID == deviceID` (`manager.go:717-719`); telemetry updates only the authenticated `c.deviceID`. Re-pair rotates token and `DisconnectDevice` closes the old socket; revoke closes socket.
- **No job payload cross-talk:** `job_offer` only sent to the selected device; event handling does not accept arbitrary attempt IDs from another device.

### OTP API abuse
- `POST /v1/otp/send` and `/verify` require valid active app API key; `GET /v1/otp/requests/{id}` and verify both scope by `app_id` (`GetOTPRequestForApp`).
- Verify: constant-time HMAC compare (`otp.ConstantTimeEqual` over HMAC-SHA256 of `(requestID, code)`); attempts incremented atomically in SQL with `WHERE status='pending'` and lock at `max_attempts`; single-use (`MarkOTPVerified` conditional); expiry/locked/failed handling in `service.go:385-456`; global `verifyMu` prevents concurrent attempt races; request IDs 96-bit random. Error responses do not leak code/hash/ciphertext; only `attempts_remaining`.
- Send/verify JSON: 64 KiB `MaxBytesReader`, `DisallowUnknownFields`, strict trailing-EOF check (`server.go:526-537`); body/validation errors generic; phone normalized E.164, purpose regex slug, reference ≤140, idempotency key required ≤128; template validation GSM-7/160 chars prevents SMS payload/header injection.
- **No app-level request-rate limit beyond recipient cooldown/quotas:** noted as accepted/operational (app quotas and SIM daily limits are configurable; prod SIM daily limit bounds spend; not a code bypass). Unauthenticated endpoint throttling gap covered in SEC-WEB-03.

### Input handling, HTTP semantics, static, health, DoS
- Go 1.22+ ServeMux method patterns: admin handlers GET/POST-specific; invalid methods get 405/404; `/v1/`, `/ws/`, `/api/` unknown paths return JSON 404, admin paths styled 404 (`handleNotFound`); no catch-all auth bypass.
- All SQL uses placeholders (including log `LIKE` filters, dynamic WHERE built from whitelisted status values); no SQL injection found; CSV export emits only validated dates and numeric metrics (no spreadsheet formula injection).
- Server timeouts configured (`ReadHeaderTimeout 10s`, `ReadTimeout 30s`, `WriteTimeout 60s`, `IdleTimeout 120s`); panic recovery returns generic 500 and logs stack/panic/path (`server.go:319-333`).
- Static serving: embedded FS `static/` only via `fs.Sub` + `http.FileServer` + StripPrefix; no traversal into templates; `GET /static/` returns a directory listing of public asset folders (css/fonts/img/js/vendor) — observed in probe; all listed assets are public and contain no secrets, so not raised as a finding (optional hardening: disable directory listing).
- `/healthz`: returns `{"status":"ok","online_devices":N,"time":...}` with `Cache-Control: no-store`; public by design for Railway healthcheck; only a fleet online count/server time disclosed — accepted minor info, not a finding.
- Proxy header caveat: `publicBaseURL` (`worker.go:15-24`) falls back to request `Host` and `X-Forwarded-Proto` only when `PUBLIC_URL` is empty; production sets `PUBLIC_URL`, so QR/ws_url host poisoning is not reachable in documented deployment (local/dev caveat only).
- Admin actions (revoke, rotate, deletes, settings changes) are not written to a dedicated audit log beyond the HTTP access log (`method/path/status/ms`); no sensitive data leak, noted as observability hardening only.
