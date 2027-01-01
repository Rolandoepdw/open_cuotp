# OpenCuOTP v1 — Design

## Problem

KHouse and future personal apps need to send and verify one-time codes by SMS to
Cuban mobile numbers (`+53`) without depending on external OTP gateways. The
sending channel is a small pool of owned Android phones with dual SIMs, connected
over the internet. The operator is one person; the system is an internal tool, not
a multi-tenant SaaS.

## Goals

- Send 6-digit OTP codes to `+53` mobile numbers and verify them with strict
  expiry, attempt and rate limits.
- Use Android phones as SMS workers: persistent WebSocket, dual SIM support,
  delivery receipts, local queue, automatic reconnect.
- Prefer a fixed sender SIM per app, but fail over to the shared pool (and,
  optionally, other apps' SIMs) when the preferred SIM is unavailable.
- Make rate limits, quotas and costs configurable from the dashboard.
- Track spending in **saldo** and **CUP**: each SMS has a price in saldo and one
  saldo has a price in CUP; the CUP cost is calculated automatically and
  snapshotted per sent SMS.
- Run locally on Windows for development and on Railway Free (single Go binary,
  SQLite on a persistent volume) for real tests and initial production.
- Everything ships complete: no placeholder UI or throwaway backend components.

## Non-goals (v1)

- Public signup, billing customers, multi-tenant isolation.
- Email/push OTP channels, external SMS gateways.
- Number outside `+53` (prefixes are configurable but default to `+535`).
- Password login to worker app, OTA updates.

## Domain model

SQLite (WAL, single writer connection) is the source of truth. Money is stored in
REAL with 4 decimals and rounded on write.

| Table | Purpose |
|---|---|
| `settings` | Single row of global policy, limits and cost settings. |
| `admins` | Dashboard administrators (bcrypt hash). Seeded from env on first boot. |
| `sessions` | Dashboard sessions (hashed token, expiry). |
| `apps` | Client apps with hashed API key, active flag, per-app overrides and quotas. |
| `sms_templates` | Template per `(app, purpose)` with `{code}` and `{minutes}`. |
| `devices` | Physical Android phones: pairing state, token hash, telemetry, max inflight. |
| `sims` | Lines inside a device: slot, phone number, plan, limits, cost overrides, titular app. |
| `otp_requests` | Verification session: phone, purpose, encrypted code, HMAC, attempts, expiry, status. |
| `sms_jobs` | One SMS delivery job per OTP request; status, timestamps, cost snapshot, failure info. |
| `sms_attempts` | Every offer/assignment of a job to a SIM/device with its lifecycle. |

Key invariants:

- A SIM has at most one `titular_app_id`; an app has at most one titular SIM
  (unique index on `sims.titular_app_id` where not null).
- A job belongs to exactly one OTP request; an OTP request has exactly one job.
- Cost is snapshotted on the job when it is `sent`. Failed-before-send jobs cost 0.
- `verified` belongs to the OTP request, never to the SMS job.
- `SENT` means the phone handed the SMS to the network; `DELIVERED` is a carrier
  receipt that may arrive late or never. A sent job without receipt stays `sent`.
- Daily counters are derived from timestamps in `America/Havana` (configurable
  timezone), not from mutable daily columns.

## Routing and failover

Selection unit is a SIM, not a device. Candidate tiers for an app A:

1. SIMs with `titular_app_id = A`.
2. SIMs with `titular_app_id IS NULL` (shared pool).
3. SIMs of other apps, only when `allow_cross_app_fallback` is enabled.

Inside a tier, pick the lowest utilization `sent_today / daily_limit`, then
lowest `sent_today`. Eligibility: device connected and active, SIM active,
present, configured, with no open attempt on that SIM, device under
`max_inflight`, and respect minimum interval between sends. Daily limit counts
sent SMS plus active queued-attempt reservations; reservations live in SQLite
(open attempts of queued jobs) so an ambiguous attempt cannot be bypassed by
another dispatch or a server restart.

Handshake for each attempt (no blind failover):

1. Server reserves SIM, creates attempt, sends `job_offer`.
2. Worker persists the job locally and answers `job_accept` or `job_reject`.
3. On accept, server sends `job_commit`; worker reports `job_started` and calls
   `SmsManager` on the subscription for the slot.
4. Worker reports `job_sent` (SENT broadcast OK) or `job_failed`.
5. Delivery broadcast later reports `job_delivered` or `job_delivery_failed`.

Failover to the next SIM happens only when an attempt fails **before** the
commit has been queued (reject, accept timeout, expiry before commit, or
`job_commit` send failure). Once `job_commit` was queued the server never
reassigns automatically: a `job_failed` after commit fails that OTP request
terminally (no second SIM), and a timeout/disconnect leaves the job queued and
ambiguous with its SIM/device reservation retained. A late `job_sent` can still
reconcile that job (even after expiry-grace closed it) and snapshot cost; if no
receipt arrives the job is closed after the OTP expiry plus a 10-minute grace.
If the outcome is ambiguous within the API wait window, `send` returns
`202 pending` and the app polls `GET /v1/otp/requests/{id}`. Worker re-sends
terminal statuses on reconnect; all server handlers are idempotent by attempt id.
On startup, orphaned pre-commit queued jobs fail safely as `server_restart`;
queued jobs with committed/started attempts stay ambiguous for late
reconciliation/expiry, and verified OTPs with a queued job are reconciled from
their winning attempt.

## Public API (`X-API-Key`)

- `POST /v1/otp/send` — headers `X-API-Key`, `Idempotency-Key` (required);
  body `{phone, purpose, reference?}`. Validates limits, creates OTP + job,
  dispatches, waits for `sent` up to the API wait timeout.
  `200 {request_id, status:"sent", expires_in_seconds}`,
  `202 {request_id, status:"pending", expires_in_seconds}`,
  `429` rate/quota/budget, `503` no device, `502` dispatch failed, `409` idempotency conflict.
  Repeating the same `Idempotency-Key` never sends another SMS.
- `POST /v1/otp/verify` — body `{request_id, code}`. `200 {verified:true}`;
  `400 invalid_code` (with attempts remaining), `410 otp_expired`,
  `429 too_many_attempts`, `404 request_not_found`.
- `GET /v1/otp/requests/{id}` — status for polling.

Errors: `{ "error": "code", "message": "human text", ...extra }`.

## Worker protocol (`/ws/worker`)

- Auth: `Authorization: Bearer <device_token>`; token from pairing.
- Pairing: admin creates device → 8-char code valid 15 min (hashed at rest) →
  worker `POST /api/worker/pair` with code + device info → one-time token.
- JSON frames. Worker sends `hello` then `heartbeat` every 15 s; server marks
  offline after 30 s without heartbeat and replies `heartbeat_ack` (outbound
  traffic keeps Railway Free awake while a worker is connected).
- Telemetry: battery, charging, model, app version, per-SIM slot presence,
  carrier and signal.
- Sim reconciliation: server creates missing SIM rows as inactive/unconfigured;
  admin sets phone number, daily limit, interval, costs, titular app and activates.
- Messages: `welcome`, `config`, `heartbeat_ack`, `job_offer`, `job_commit`;
  worker sends `hello`, `heartbeat`, `job_accept`, `job_reject`, `job_started`,
  `job_sent`, `job_failed`, `job_delivered`, `job_delivery_failed`.
- Reconnect: exponential backoff with jitter; worker replays unsettled results.

## OTP and limits

- Code: `crypto/rand`, default 6 digits (4–8 configurable). Stored as HMAC-SHA256
  plus AES-GCM ciphertext while pending so failover can re-render the SMS; ciphertext
  and code hash are cleared on terminal states (verify, expiry, lock, dispatch fail).
  The master secret comes from `OTP_SECRET` (32 bytes base64, external to SQLite);
  HTTPS deployments fail closed without it. Plain-http local dev may fall back to a
  legacy DB-stored secret with a warning; when `OTP_SECRET` is set any legacy DB secret
  row is deleted. Pairing-code verifiers use HMAC with the same master key.
  TTL is validated in whole minutes (60–3600 s, multiple of 60) so `{minutes}`
  in the SMS is exact. Template validation uses the app's effective digits/TTL
  and settings/app changes that would make any saved template overflow one
  GSM-7 segment are rejected.
- Verification: constant-time HMAC compare; max attempts; single use; expiry;
  success is idempotent.
- Global limits: kill switch, allowed prefixes, OTP TTL, digits, max attempts,
  resend cooldown per recipient, max OTP requests per recipient per day, global
  daily sent SMS, global daily budget CUP, cross-app fallback toggle, timezone.
- App overrides: TTL, max attempts (nullable inherit); daily sent SMS quota (0 =
  unlimited); daily budget CUP (0 = unlimited).
- SIM settings: daily limit, minimum interval, active, titular app, SMS price in
  saldo override, CUP per saldo override.
- Recipient protections (cooldown, daily max) are global across apps.

## Cost model

- Global: `sms_price_saldo` (saldo per SMS, default 1) and `saldo_price_cup`
  (CUP per one saldo, default 1).
- Per SIM overrides: `sms_price_saldo_override`, `saldo_price_cup_override`.
- Effective values come from SIM override or global; `cost_cup = round(sms_price_saldo * saldo_price_cup, 4)`.
- On `job_sent` snapshot `cost_saldo` and `cost_cup` in the job. Spend metrics sum
  snapshot over jobs with `sent_at` in range, grouped by app, SIM and phone.
- Budget checks use today's spend in CUP plus queued reservations priced at the
  highest effective cost among SIMs eligible for the app (active, present,
  numbered, with remaining quota, device active and route allowed); quota checks
  use sent SMS plus queued reservations.
- Recipient cooldown and daily OTP quota count only requests whose job reached
  dispatch; pre-send dispatch failures (`no_device`, `sending_disabled`, etc.) do
  not consume them. Verification rate is `verified / sent`; dispatch failures are
  shown separately in the funnel.
- Terminal OTP history is purged after `RETENTION_DAYS` (default 90; 0 disables)
  with its jobs/attempts; pending requests and queued jobs are never purged. Manual
  terminal delete is available per log. SQLite runs with `secure_delete=ON` and a
  WAL checkpoint/truncate after deletes, so deleted rows are zeroed rather than left
  in free pages/WAL; backups still copy the whole live DB (including non-terminal
  data) and must be encrypted and access-restricted. DB directory/file are 0700/0600.

## Dashboard (server-rendered, embedded)

Go `html/template` + HTMX + small vanilla JS (no Node build), embedded in the
binary. Spanish UI. Pages: login; overview (live cards + devices every 5 s);
apps (CRUD, API key shown once/rotate, overrides, templates per purpose); phones
and SIMs (pairing QR/code, telemetry, pause/revoke, SIM configuration, cost
overrides); logs (OTP + job detail, attempts, filters, pagination); metrics
(date/app filters, funnel, rates, spend, breakdowns by app/SIM/device, CSV);
settings (global limits, costs, admin password). CSRF token per session.

## Worker Android (Kotlin, dual SIM)

- `minSdk 26`, no Play Services, sideloaded APK.
- Foreground service (`specialUse`) + partial wake lock + boot receiver; UI
  checklist for permissions, battery optimization exemption and Xiaomi autostart.
- OkHttp WebSocket with auth header, 15 s heartbeat, backoff + jitter, and a 15 s
  handshake watchdog; local SQLite queue (device-protected storage); committed
  jobs recovered only after server time is known from `welcome`/`config`; stale
  `sending` rows remain ambiguous instead of being reported failed; replay takes
  the newest 500 terminal rows; raw SENT codes are stored even if DELIVERED
  arrives first; 401/403 rejection persists until re-pair; per-subscription
  `SmsManager`; explicit `PendingIntent` broadcasts for SENT and DELIVERED.
- Pairing via URL + code form and QR scan; a scanned QR always shows origin, code
  and an SMS-control warning requiring explicit confirmation before pairing.
- Release build requires HTTPS/WSS and validates that pairing `ws_url` matches the
  entered server origin (scheme/host/port, path `/ws/worker`); changing server origin
  requires unpair/re-pair and never reuses the old bearer token. Debug build allows
  cleartext for local LAN tests.
- Local job SQLite clears phone/body on terminal states, prunes ambiguous rows after
  24 h and terminal rows after 48 h, enables `secure_delete`, wipes legacy CE DBs and
  is cleared on unpair/re-pair. Backup/D2D transfer is excluded via `dataExtractionRules`;
  `BootReceiver` is not exported.

## Deployment

- Local: `go run ./cmd/opencuotp` with `.env` (set `ADMIN_PASSWORD`, min 12 chars).
- Railway Free: one service, volume mounted at `/data`, Dockerfile build (non-root
  UID 10001, `su-exec`, `/data` fixed to 0600/0700 at start), `DATABASE_PATH=/data/opencuotp.db`,
  `PORT` from Railway, `PUBLIC_URL` for QR, `COOKIE_SECURE=true`,
  `TRUSTED_PROXY_HOPS=1`, and `OTP_SECRET` from the platform secret store (32 random
  bytes base64). Base images are pinned by digest. US East region; HTTPS/WSS automatic.
  Worker in Cuba connects directly.
- Healthcheck `GET /healthz`.
