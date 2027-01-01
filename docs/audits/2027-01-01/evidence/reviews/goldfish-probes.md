# OpenCuOTP — Security probe findings (Goldfish, Elephant-Goldfish model)

- **Target:** `C:\Rolando\AProjects\open_cuotp` at HEAD `476c5df` (read-only; no repo edits, no commits, no production mutations, no secrets printed).
- **Method:** read-only code review + baseline tests and targeted adversarial probe tests in a temp copy:
  - Copy: `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-probes` (`.env`, `.tmp`, `node_modules` excluded).
  - Probe source: `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-probes\web\sec_probe_test.go`
  - Full probe output: `C:\Users\Rolando\AppData\Local\Temp\opencode\probes-run3.txt` (admin GET probe: `probes-run4-adminGET.txt`).
  - Baseline: `go test -count=1 ./...` → `config`, `otp`, `pool`, `service`, `store`, `web` all `ok`; `go vet ./...` clean (`sec-probes\baseline-go-test.txt`, `baseline-go-vet.txt`).
  - Reproduce probes:
    ```powershell
    cd C:\Users\Rolando\AppData\Local\Temp\opencode\sec-probes
    go test -count=1 -run TestSecProbe -v ./web
    ```
- **Summary:** no P0/P1 auth bypass, CSRF bypass, XSS, cross-app IDOR, path traversal, or session-forgery issue was found. Verified issues are availability/DoS and hardening gaps (2×P2 verified, 1×P2 deployment-dependent, 3×P3 verified, 1×P3 CI hardening suspect).

## Findings (ordered by severity)

| ID | Sev | Status | Title | Primary location |
|---|---|---|---|---|
| SEC-PROBE-01 | P2 | VERIFIED | Unauthenticated `/login` reads/parses up to 10 MB body before rate-limit check (memory/CPU DoS) | `web/auth.go:37-51` |
| SEC-PROBE-02 | P2 | VERIFIED locally / SUSPECTED prod | Login limiter bucket is TCP peer IP only → shared-proxy admin login lockout DoS (Railway) | `web/auth.go:16-24`, `web/server.go:464-515` |
| SEC-PROBE-03 | P2 | VERIFIED | Unauthenticated worker pairing endpoint has no rate limit; each invalid attempt is a SQLite write serialized on the single DB connection (cross-endpoint DoS) | `web/worker.go:44-80`, `internal/store/devices.go:236-251`, `internal/store/store.go:64` |
| SEC-PROBE-04 | P3 | VERIFIED | Password-change endpoint has no attempt throttling; unlimited bcrypt guesses with a valid session, even while `/login` is locked | `web/handlers_settings.go:97-124` |
| SEC-PROBE-05 | P3 | VERIFIED | Reflected `ok`/`err` query flash renders arbitrary escaped text as success/error toasts (content spoofing, no XSS) | `web/server.go:258-259`, `web/templates/layout.html:106-123`, `web/templates/login.html:41` |
| SEC-PROBE-06 | P3 | VERIFIED | Hardening gaps: no HSTS at app layer, `/static/` directory listing, `CookieSecure` defaults false without https `PUBLIC_URL` | `web/server.go:140-144,307-317`, `internal/config/config.go:39-43` |
| SEC-PROBE-07 | P3 | SUSPECTED (supply-chain hardening) | New CI uses mutable action major tags; Gradle wrapper lacks `distributionSha256Sum` | `.github/workflows/ci.yml:20-21,47-48`; `android/gradle/wrapper/gradle-wrapper.properties:3-5` |

---

### SEC-PROBE-01 — P2 — VERIFIED — Unauthenticated `/login` body parsing before rate limiter (memory/CPU DoS)

**Location:** `web/auth.go:37-51` (`r.ParseForm()` at line 38 runs before `login.reserve` at line 47; handler has no `http.MaxBytesReader`), `cmd/opencuotp/main.go:79-86` (30 s `ReadTimeout`, no concurrency/body cap), `web/server.go:425-437` (`requireCSRF` also relies on `ParseForm` on authenticated routes). Go stdlib `net/http/request.go` `parsePostForm` caps `application/x-www-form-urlencoded` bodies at **10 MB** and reads them fully into memory before returning.

**Impact:** An unauthenticated attacker can POST large `application/x-www-form-urlencoded` bodies to `/login`. The handler always reads/parses the whole body before checking the login limiter, so:
- Even after the login limiter is locked (429), the full body is still read and parsed.
- An 8 MB body caused ~24.3 MB of total allocations (~3× amplification) and ~13.6 ms CPU on the probe machine per request; 10 MB is the stdlib cap. With concurrent connections (30–50 × ~8–10 MB, up to 30 s `ReadTimeout`), a small Railway container can be driven into GC pressure/OOM and CPU starvation by unauthenticated traffic.
- Other public endpoints are bounded properly: `/api/worker/pair` uses `MaxBytesReader(8 KB)` (`web/worker.go:45`) and `/v1/otp/*` uses `MaxBytesReader(64 KB)` (`web/server.go:527`).

**Repro/output** (`TestSecProbeLoginBodyAllocEvenWhenLocked`, direct handler, lock limiter first with 8 small bad logins; then send body even though limiter is locked):
```text
locked login with correct password: status=429
POST /login body=2097182B locked status=429 dur=5.0756ms totalAllocDelta=6.5MB ratio=3.3x
POST /login body=8388638B locked status=429 dur=13.5539ms totalAllocDelta=24.3MB ratio=3.0x
```
Comparison from same suite: `POST /api/worker/pair` with 2 MB body → status 400, allocation delta **0.1 MB** (`TestSecProbeWorkerPairInputLimitsAndUniformErrors`); `POST /v1/otp/send` with valid key and 2 MB body → status 400 in <1 ms (`TestSecProbeAPIBodyLimitsAndAuth`). Also verified Go 1.26 `urlmaxqueryparams` 10k param cap prevents parameter-count amplification, but not the body read/allocation itself.

**Recommended direction (not implemented):** Wrap `/login` body with `http.MaxBytesReader` with a small limit (e.g., 8–16 KB) before `ParseForm`; optionally reject oversized `Content-Length` early and/or apply a server-wide body limit middleware; consider counting/limiting login attempts before expensive body parsing where possible. Ensure the limiter still applies to malformed oversize requests without reading the full body.

---

### SEC-PROBE-02 — P2 — VERIFIED locally / SUSPECTED production — Login limiter keyed only on TCP peer IP → shared-proxy admin login lockout

**Location:** `web/auth.go:16-24` (`clientIP` returns `RemoteAddr` host only, explicitly ignores `X-Forwarded-For`), `web/server.go:464-515` (`loginLimiter`: 8 attempts / 10 min per IP key, `reserve` increments before password check). Production is deployed on Railway behind its TLS edge/reverse proxy (`README.md:248-256`, `.railway/railway.ts`; README documents `PUBLIC_URL=https://opencuotp-production.up.railway.app`, `COOKIE_SECURE=true`). A reverse proxy terminates TLS and opens a new TCP connection to the container, so Go sees the proxy's IP in `RemoteAddr` for all users (cannot be confirmed without reading production peer state; marked SUSPECTED for production topology).

**Impact / threat scenario:** An unauthenticated attacker sends 8 failed `POST /login` requests every 10 minutes. If all requests share the proxy `RemoteAddr`, the limiter bucket for the legitimate admin is exhausted; the admin's correct password then gets `429` and the dashboard login is unavailable indefinitely (8 requests per 10 min keeps the 10-minute window saturated). Existing sessions (7-day TTL) remain usable, so impact is admin login/availability, not API/worker operation. If Railway uses multiple proxy egress IPs, the attacker must hit each peer IP (or the bucket is split across peers, giving a small multiplier on guesses); either way the per-IP model is mismatched with a reverse-proxy deployment. Note this behavior is the direct tradeoff of the prior fix for XFF spoofing (`docs/egm/review-goldfish.md` #1).

**Repro/output** (`TestSecProbeLoginLimiterIgnoresXFFAndLocksSharedProxy`, direct handler with `RemoteAddr` simulating a shared proxy peer and rotating `X-Forwarded-For`):
```text
correct password from same proxy RemoteAddr with new XFF -> status=429
correct password from different RemoteAddr -> status=303 set-cookie=true
```
8 bad attempts from `10.20.30.40:*` with `X-Forwarded-For: 198.51.100.1..8` all returned 401; next request with the correct password from the same peer and a new XFF returned 429; a request from a different peer `10.20.30.41` succeeded (303 + `Set-Cookie`). Varying XFF did not bypass the limiter.

**Recommended direction (not implemented):** Derive the client identity from a trusted-proxy-aware config (only trust forwarding headers from known proxy hops/IP ranges, parse correctly and bounded), or add an account/global throttle/backoff that cannot be exhausted by a single shared-IP bucket; optionally rate-limit per `(client IP key, username)` with a global per-username ceiling and/or progressive delay that does not permanently lock the sole admin out. Keep anti-XFF-spoofing (do not trust arbitrary client headers).

---

### SEC-PROBE-03 — P2 — VERIFIED — Unauthenticated worker pairing lacks rate limit; invalid attempts are serialized SQLite writes

**Location:** `web/worker.go:44-80` (`handleWorkerPair`: public route `POST /api/worker/pair`, no limiter/lockout, reads up to 8 KB JSON, then calls `CompletePairing`), `internal/store/devices.go:236-251` (`CompletePairing` runs `UPDATE devices SET ... WHERE pairing_code_hash = ? AND pairing_expires_at > ?` for every attempt, including invalid codes), `internal/store/store.go:64` (`db.SetMaxOpenConns(1)`), `internal/otp/otp.go:361-373` (pairing code = 8 chars from 32-char alphabet → 40 bits, TTL 15 min). Same unthrottled DB-lookup class exists on `/v1/*` bogus API keys (`web/api.go:15-38`) and `/ws/worker` bogus bearer tokens (`web/worker.go:82-106`), though those are reads.

**Impact:** 
- No rate limit or lockout: 40 sequential invalid pairing attempts all returned 400 (never 429); during a 24-goroutine flood, 2,101 invalid attempts were processed (all 400) in the sub-second flood window with no throttling.
- Because SQLite has a single connection (`MaxOpenConns(1)`), each invalid pairing attempt executes a write-path UPDATE that serializes with all other DB work (session lookups, dashboard queries, API auth/verify/status, worker heartbeats/dispatch). Measured authenticated `GET /apps` latency rose from baseline p50 0.51 ms / p95 0.70 ms to p50 7.3 ms / p95 25.1 ms (~14× p50, ~36× p95) under just 24 local flood goroutines (max 26.5 ms). On a small single-instance Railway container this is an unauthenticated, cheap cross-endpoint degradation/DoS vector; scaling concurrency increases the serialization stall.
- Online brute force of the 40-bit pairing code is still impractical at observed rates (32^8 ≈ 1.1e12; at a few thousand/s locally, 15-min window yields a tiny success probability), but the missing throttle removes defense in depth and permits database write amplification.

**Repro/output** (`TestSecProbePairingNoRateLimitAndDBContention`, `probes-run3.txt`):
```text
40 sequential invalid pairing attempts statuses=map[400:40]
pair flood: total=2101 status400=2101 other=0 err=<nil>
GET /apps latency baseline p50=510.5µs p95=695.9µs max=1.0338ms; during pair flood p50=7.3055ms p95=25.0942ms max=26.477ms
```
Also `30 bogus API key requests statuses=map[401:30]` (no 429) in `TestSecProbeAPIBodyLimitsAndAuth`.
Checked-clean for pairing semantics (separate probes): single-use atomic under concurrent redemption (`[200 400]` or `[400 200]`), normalization accepts lowercase/extra spaces/hyphens, expired code rejected, invalid vs expired error bodies identical (`invalid_pairing_code` / "código de emparejamiento inválido o vencido"), 2 MB body rejected in 0 ms with 0.1 MB allocation and unknown/trailing fields rejected, 40-bit crypto/rand generation.

**Recommended direction (not implemented):** Add per-IP and global token-bucket rate limiting/throttling on `POST /api/worker/pair` (and ideally failed API-key/WS bearer auth) before touching the DB; consider a cheap negative cache or delaying DB writes for malformed/unknown formats, and cap concurrency on this public write path. Keep single-use atomic `UPDATE` semantics; do not weaken it.

---

### SEC-PROBE-04 — P3 — VERIFIED — Password-change endpoint not throttled (bcrypt oracle with stolen session)

**Location:** `web/handlers_settings.go:97-124` (`handlePasswordUpdate` requires session + CSRF, validates new password, then `s.st.AuthenticateAdmin(..., current)` at line 114; no login limiter/reserve/backoff), route `web/server.go:189`. By contrast, `/login` uses `loginLimiter` (`web/auth.go:47`, `web/server.go:487-509`).

**Impact / threat scenario:** An attacker who has a valid session cookie (7-day TTL; HttpOnly/Secure/SameSite Lax, but e.g. stolen via endpoint compromise/shared browser/unattended device) can make unlimited online guesses of the current admin password via `POST /settings/password` with the session CSRF token. This completely bypasses the `/login` limiter (verified: `/login` was locked with 429 at the same time). Each guess runs bcrypt (measured ~54 ms/attempt; ~18 guesses/sec single-threaded on this machine). Success lets the attacker set a new password, which deletes all sessions and locks out the legitimate admin persistently. Prerequisite (existing session) limits severity to P3, but it undermines the login lockout as a credential-guessing control.

**Repro/output** (`TestSecProbePasswordChangeUnthrottled`): login limiter locked for the client IP (9th `POST /login` with correct password → 429), then 12 wrong `current_password` submissions via `/settings/password` using the existing session and CSRF:
```text
12 wrong-current-password attempts via /settings/password all processed while /login locked in 648.2712ms (avg 54.022583ms/attempt)
```
All returned the normal "La contraseña actual no es correcta." notice (no 429/throttle); original password remained valid and new password was not applied.

**Recommended direction (not implemented):** Apply a shared auth-attempt limiter/backoff to failed current-password checks on `/settings/password` (per session/admin/IP), invalidate/rotate the session after repeated failures, and consider requiring a fresh login/re-auth for password changes.

---

### SEC-PROBE-05 — P3 — VERIFIED — Reflected `ok`/`err` flash query parameters (content spoofing; escaped, no XSS)

**Location:** `web/server.go:251-267` (`baseData`: `"Flash": r.URL.Query().Get("ok")`, `"FlashErr": r.URL.Query().Get("err")`), rendered in `web/templates/layout.html:106-123` (`{{.Flash}}`, `{{.FlashErr}}`) and `web/templates/login.html:41` (`{{.Flash}}` on the login page for `?ok=`).

**Impact:** Any URL to `/login` (or admin pages) can inject arbitrary attacker-chosen text into the trusted origin's success/error toast/banner. Payload is HTML-escaped by `html/template` (verified), so this is not XSS; it is UI redress/content spoofing (e.g., an attacker sends `/login?ok=Aviso falso: tu sesión expiró, vuelve a entrar` or fake instructions/links look like a genuine green success alert). Low severity but real and unauthenticated on `/login`.

**Repro/output** (`TestSecProbeXSSHeadersCookiesRedirectsStatic`, `probes-run3.txt`):
- `GET /login?ok=<escaped payload>` status 200; `login?ok=` reflects arbitrary escaped text into green success alert; raw `<img src=x onerror=alert(1)>` was absent, HTML-escaped form `&lt;img src=x onerror=alert(1)&gt;` was present.
- Stored/reflected XSS probes in app name, device name, template name/body, OTP reference and `/logs?q=` were all escaped (no raw `<img src=x onerror=` / `<svg/onload=` in `/apps`, `/apps/{id}`, `/devices`, `/logs`, `/logs/{id}`).

**Recommended direction (not implemented):** Do not render arbitrary query-string text; map flash keys to server-side fixed message codes/allowlisted strings (or sign/one-time server-side flash storage). If arbitrary text is retained for validation errors, keep it strictly server-generated.

---

### SEC-PROBE-06 — P3 — VERIFIED — Low-risk hardening gaps (HSTS, static listing, Secure cookie default)

**Locations / evidence:**
1. **No HSTS at app layer:** `web/server.go:307-317` sets nosniff, X-Frame-Options, Referrer-Policy, Permissions-Policy, CSP, but no `Strict-Transport-Security`. Observed response headers (including login, API, WS 401) lacked HSTS. Production README uses `https://opencuotp-production.up.railway.app` (`README.md:248-255`), so first-visit HTTP→HTTPS protection depends on Railway edge behavior (not probed on production). Low.
2. **Static directory listing:** `web/server.go:140-144` serves embedded `static/` through `http.FileServer`; `GET /static/` returns 200 HTML listing `css/ fonts/ img/ js/ vendor/`. Only public assets are exposed (no traversal to templates/source: probes `/static/../templates/layout.html`, `%2e%2e`, `..%2f`, backslash, `..;` → 307/404, no template/source leak). Minor info disclosure/hardening.
3. **Conditional Secure cookie default:** `internal/config/config.go:39-43` sets `CookieSecure` from `COOKIE_SECURE` or `strings.HasPrefix(PublicURL, "https://")`; with `PUBLIC_URL` unset/non-https and `COOKIE_SECURE` unset it is `false` (probe `TestSecProbeConfigCookieSecureDefaults`: `CookieSecure=false PublicURL=""`; with https URL → `true`). README production variables document both `PUBLIC_URL=https://...` and `COOKIE_SECURE=true` (`README.md:243,255`), so production is configured correctly, but a misconfigured/local reverse-proxy deployment could issue non-Secure session cookies. Cookie itself verified: `HttpOnly=true Secure=true SameSite=Lax Path=/ MaxAge=604800 Domain=""` when secure=true; `Secure=false` when config false; logout/expiry server-side verified.

Also observed (contractual/low): `GET /healthz` exposes only `{"status","online_devices","time"}` (`web/server.go:209-215`, verified keys/body); `GET /static/` directory listing and missing HSTS are the only header/static issues found. All responses tested carried `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, CSP `default-src 'self'; script-src 'self'; ...; frame-ancestors 'none'; form-action 'self'` (no inline script; `style-src 'self' 'unsafe-inline'` present); admin/login `Cache-Control: no-store`, static `public, max-age=3600`.

**Recommended direction (not implemented):** Add HSTS when served via TLS (or document edge responsibility), disable directory listings (custom static handler or index), and consider defaulting/forcing Secure cookies when behind TLS termination or in production.

---

### SEC-PROBE-07 — P3 — SUSPECTED (hardening) — New CI/Gradle supply-chain pinning gaps

**Locations:** `.github/workflows/ci.yml:20-21,47-48` uses mutable major tags (`actions/checkout@v4`, `actions/setup-go@v5`, `actions/setup-java@v5`); `android/gradle/wrapper/gradle-wrapper.properties:3-5` uses `distributionUrl=https\://services.gradle.org/distributions/gradle-9.5.0-all.zip` with `validateDistributionUrl=true` but no `distributionSha256Sum`.

**Assessment:** No secret exposure found in the workflow: `permissions: contents: read` (line 8), triggers `push`/`pull_request` (line 6; not `pull_request_target`), no secrets referenced; CI only builds/tests (no deploy/publish). `.dockerignore` excludes `.env`, `.env.*`, `.tmp`, `.git`, `android`, `node_modules`, `.railway`, docs (secrets not baked); final image copies only binary. Risk is supply-chain integrity hardening (action tag retagging / Gradle distribution integrity) — not an empirically reproduced exploit; P3 for completeness given new CI code.

**Recommended direction (not implemented):** Pin GitHub Actions to full commit SHAs (with Dependabot/renovate updates) and add `distributionSha256Sum` for the Gradle wrapper distribution.

---

## Checked-clean coverage (probes + code review)

**Auth / sessions / CSRF**
- All 18 admin POST routes verified CSRF-enforced (`403` without/wrong token; `X-CSRF-Token` header accepted; `_csrf` query-only rejected; multipart-only `_csrf` rejected; state unchanged): `/logout`, `/apps`, `/apps/{id}`, `/apps/{id}/rotate-key`, `/apps/{id}/delete`, `/apps/{id}/templates`, `/templates/{id}`, `/templates/{id}/delete`, `/devices`, `/devices/{id}`, `/devices/{id}/pairing-code`, `/devices/{id}/pause`, `/devices/{id}/resume`, `/devices/{id}/revoke`, `/sims/{id}`, `/logs/{id}/delete`, `/settings`, `/settings/password` (`TestSecProbeCSRFAllAdminPostRoutes`).
- All 14 admin GET routes including new partials (`/partials/devices/{id}/pairing`, `/partials/devices/{id}/sims`, etc.) redirect unauthenticated callers (`303 /login`), and HTMX requests get `401 + HX-Redirect: /login` (`TestSecProbeAdminGETRoutesRequireSession`). Unauthenticated POSTs behave the same.
- Login limiter atomic reserve verified; rotating X-Forwarded-For cannot bypass it (but see SEC-PROBE-02 for shared-proxy lockout).
- Session cookie attributes verified (HttpOnly, SameSite=Lax, Path=/, conditional Secure, no Domain, 7-day MaxAge); server-side session expiry verified (`UPDATE sessions expires_at` → `303 /login` + expired cookie); logout invalidates old cookie server-side (`303 /login` on reuse). Password change deletes all sessions for admin in `internal/store/admins.go:94-104` (code-verified). Cookie values are 256-bit random, DB stores SHA-256 hash; CSRF tokens 192-bit random, constant-time compare.

**XSS / headers / redirects / static**
- Stored and reflected payloads (`<img src=x onerror=...>`, `<svg/onload=...>`) escaped in app name/detail, device name, template name/body, OTP reference, logs list/detail and `q` filter, login username/flash (`TestSecProbeXSSHeadersCookiesRedirectsStatic`).
- Templates contain no inline scripts/event handlers; CSP `script-src 'self'` only; `template.URL` is used solely for generated `data:image/png;base64` QR (safe, server-generated); `app.js` DOM writes use `textContent`/`innerHTML` only from static button markup.
- Security headers present on login/health/static/API 404/admin responses (nosniff, DENY, Referrer-Policy, Permissions-Policy, CSP); admin/login `no-store`; API JSON content-type; static public cache.
- No open redirect: login with `next=https://evil...`, `Host: evil.example`, `X-Forwarded-Host: evil.example` returned `Location: /`; PRG redirects are relative numeric paths; flash messages are URL-encoded query values; `withFlash` parses internal paths only.
- Path traversal attempts on `/static/` (`../`, `%2e%2e`, `..%2f`, `..\`, `..;`, double slash) all failed (307/404, no template/source leak). `/static/` directory listing exposes only public asset folders (see SEC-PROBE-06).
- HTTP method/path edges: `POST /healthz`, `GET /logout`, `POST /login/extra` → 404; `PUT /v1/otp/send` → JSON 404; `DELETE /apps` → HTML 404; `GET /static` → 307; `POST /ws/worker` → JSON 404; no mutations via GET/logout.

**PRG / reveal one-time secrets**
- `POST /apps` and `POST /devices` → 303 with `reveal=rv_...`; token is 27 chars (`rv_` + 24 hex = 96-bit), one-time, expiry-bound, admin/kind/target-bound: wrong target does not reveal and does not consume; correct target reveals once; second GET does not re-expose; reload without reveal and `/partials/devices/{id}/pairing` do not expose code/QR/key; expired item rejected and pruned on next `put` (`TestSecProbePRGRevealBindingAndPairingConcurrency`).
- Pairing code single-use atomic under concurrency (exactly one 200 and one 400), old device token invalid after re-pair, normalized input accepted (`lowercase + spaces/hyphens`), expired code rejected, error bodies uniform; pairing HTTP body capped 8 KB (`TestSecProbeWorkerPairInputLimitsAndUniformErrors`, PRG test).
- API key rotation invalidates old key immediately (`401` old vs `200` new) (`TestSecProbeAPIIDORAndIdempotencyScoping`).

**API auth / IDOR / brute force**
- Cross-app isolation verified: app B cannot `verify` or `GET status` for app A's request (`404 request_not_found`, identical body to nonexistent ID, A's request remains `pending`); after A verifies, B still gets 404; cross-app `Idempotency-Key` reuse does not replay/collide (B gets its own new request, 503 no_device in test env, not A's request; key scoped by `(app_id,key)`). Old API key after rotation 401, new key 200.
- Verify brute-force lock verified: 5 attempts max; sequential wrong attempts → 4×400 with `attempts_remaining` 4,3,2,1 then 429 `too_many_attempts`; correct code after lock rejected 429; 20 concurrent wrong attempts → 0 successes, DB attempts exactly 5, status locked (`TestSecProbeVerifyBruteForceLimit`). `verifyMu` serializes.
- API body/input: missing key 401 `missing_api_key`, bad key 401 `invalid_api_key`, inactive app 403 `app_inactive`; unknown JSON field/trailing token/garbage rejected 400 `invalid_json`; 2 MB body rejected (64 KB `MaxBytesReader`) in <1 ms; error bodies generic, no SQL/stack leaks; note: API has no rate limit on invalid keys (30 all 401; folded into SEC-PROBE-03).
- Verify on already-verified request returns `200 verified:true` even for a wrong code (idempotent state response; same info as status endpoint; observed and not considered a vulnerability).

**Worker WebSocket**
- Auth: no auth / bogus token → 401 JSON; revoked token → 401 (revoke sets `token_hash=NULL`, so handler's explicit `403 device_revoked` branch is reached only if token hash remains; reject still enforced); old token after re-pair invalid.
- Origin: `CheckOrigin` always true, but auth is Bearer header only (no cookie/session auth), so foreign Origin WebSocket with valid token succeeds and no browser CSWSH path exists; no cookie ambient auth.
- Limits: 65 KB message → server close 1009 (`read limit 64 KB`, `pool/hub.go:82`); malformed JSON ignored, connection remains usable and heartbeat gets `heartbeat_ack`; unknown types ignored; JSON decode in `handleMessage`.
- IDOR/state: device B sending `job_started`/`job_sent`/`job_delivered` for A's attempt leaves attempt `offered`, delivery code nil, job `queued`, OTP `pending`; device A's own `job_sent` reconciles job to `sent` (ownership checks in `routeWaiter`/`handleUnrouted`/`applyDelivery`, verified by probe `TestSecProbeWorkerWSAuthOriginLimitIDOR`).
- No unauthenticated DB-free WS upgrade; readPump read limit and hub stale-close (`offlineAfter`) code-reviewed.

**Error/secret leakage, health, retention**
- API/worker pairing/login error bodies generic; pairing invalid vs expired identical; panic recovery returns generic 500 JSON/HTML and logs stack server-side only; request log logs path/method/status/ms, **not query string** (`web/server.go:345-356`, so reveal tokens/flash are not logged); `/healthz` exposes only `status`, `online_devices`, `time`.
- Retention (`RETENTION_DAYS` default 90) and manual delete: `PurgeOldOTPRequests` deleted old terminal request + cascade job/attempt; preserved old `pending` request and old terminal request with `queued` job; manual `DeleteOTPRequest` rejects pending request and queued job with `ErrConflict`, deletes terminal with job cascade (`TestSecProbeRetentionAndDeleteCascade`). Legacy FKs and `ON DELETE CASCADE` enabled via DSN `_pragma=foreign_keys(1)`.
- Crypto helpers reviewed: API/device/session tokens 256-bit `crypto/rand`; OTP code uniform digits with rejection sampling; HMAC-SHA256 code hash bound to request ID and AES-GCM sealed code bound to request ID, constant-time compare; pairing 40-bit `crypto/rand` alphabet with hash-at-rest and 15-min TTL. `.dockerignore`/`.gitignore` exclude `.env*`, `.tmp`, keystore; no secrets printed during testing; `.env`/`.tmp/railway-info.json` not read.
