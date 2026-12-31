# Goldfish Core-Logic Audit — OpenCuOTP (OTP, jobs, limits, costs, verification, expiry, persistence)

- **Auditor role:** fresh-context adversarial Goldfish auditor (Elephant-Goldfish Model).
- **Repo audited:** `C:\Rolando\AProjects\open_cuotp` (read-only; `git status --porcelain` clean at end, no commits).
- **Reference commit:** `77c6e79` base + later docs/web commits (HEAD `a38a039`).
- **Scope:** core business logic in `internal/otp`, `internal/store`, `internal/service`, `internal/config`, `cmd/opencuotp`, plus interaction points with `internal/pool` and `web` only where needed to trace service/store behavior. **Security topics excluded** (authn/authz, hashing, CSRF/XSS, secrets, headers, supply chain).
- **Date:** 31 Dec 2026.
- **Method:** static review of all scoped Go files + schema/migrations and scoped READMEs; baseline test run; adversarial probe tests written only in a temporary copy of the repo. No file in the repo was modified, no production access, no SMS.

## Probe harness

Repo copied to `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-core` (`.env` deleted from the copy; `android/`, `.git/` excluded).

Baseline on the copy before adding probes:

```
go test -count=1 ./internal/otp ./internal/store ./internal/service
ok  github.com/Rolandoepdw/open_cuotp/internal/otp
ok  github.com/Rolandoepdw/open_cuotp/internal/store
ok  github.com/Rolandoepdw/open_cuotp/internal/service
```

Probe files added **only in the temp copy**:

- `internal/store/probe_dst_test.go`
- `internal/store/probe_expiry_test.go`
- `internal/store/probe_tz_test.go`
- `internal/service/probe_service_test.go`
- `internal/service/probe_budget_test.go`
- `internal/service/probe_budget_helpers_test.go`

Full probe run (all probes pass, i.e. they reproduce the behaviours described below):

```
cd C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-core
go test -count=1 -v -run "TestProbe" ./internal/store ./internal/service
# also: go test -count=1 ./...   => all packages ok (including probes)
# also: go vet ./...             => clean
```

Saved output: `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-core-probes.log`.

---

## Findings (ordered by severity / impact)

### GF-CORE-01 — P2 moderado — VERIFIED
**Failed-before-send requests burn the recipient cooldown and the daily per-recipient OTP quota even though no SMS was sent**

- **Where:**
  - `internal/store/otp_jobs.go:530-536` (`LastOTPRequestTime`: `SELECT MAX(created_at) FROM otp_requests WHERE phone = ?`, no status/job filter)
  - `internal/store/otp_jobs.go:538-544` (`CountOTPRequestsByPhoneInRange`: counts every row in `otp_requests`; comment says "counts accepted OTP requests")
  - `internal/service/service.go:171-199` (cooldown and `MaxOTPPerRecipientPerDay` checks)
  - `internal/store/otp_jobs.go:452-471` (`MarkJobFailedDispatch` leaves the `otp_requests` row persisted with `status='failed'`)
- **Impact:** After a transient dispatch failure (`503 no_device`, `503 sending_disabled`, `502 send_failed` before SENT), the failed request still has a row in `otp_requests`. Consequences:
  1. A new send attempt to the same recipient with a new key within `resend_cooldown_seconds` gets `429 cooldown` even though the first attempt never sent an SMS.
  2. Each failed attempt consumes one slot of `max_otp_per_recipient_per_day` (production setting 10/day), even though no OTP reached the user. During an outage, a few quick retries can exhaust the recipient's daily quota without any SMS.
  3. This is inconsistent with app/global SMS quotas and budgets, which count only `sent` + `queued` jobs (`UsageInRange`, `internal/store/queries.go:306-323`), so failed requests are not charged against app quotas but are charged against recipient protections.
- **Reproduction / evidence:** `TestProbeFailedDispatchBurnsCooldownAndDailyQuota` in `internal/service/probe_service_test.go`:
  - fixture fake dispatcher returns `failed/no_device`; first send returns `no_device`; second send to same phone with different key (`fail-2`) returns `cooldown`.
  - `CountOTPRequestsByPhoneInRange` after 1 failed dispatch returns `n=1`; `LastOTPRequestTime` returns the failed request timestamp.
  - second fixture with `MaxOTPPerRecipientPerDay=1`, `ResendCooldownSeconds=0`: failed `no_device` send, then dispatcher switched to `sent`, next send with new key returns `recipient_daily_limit`.
  - Observed output:
    ```
    OTP requests counted today for phone after 1 failed dispatch: n=1 last=1798743520085 (now=1798743520085)
    --- PASS: TestProbeFailedDispatchBurnsCooldownAndDailyQuota (0.03s)
    ```
    (`fail-2` and `fail-b` assertions passed: `cooldown`, `recipient_daily_limit`.)
  - Real production corroboration in `docs/egm/audit-brief.md` §2: the two `503 no_device` test requests (`v101-locked`, `v101-locked-2`) remain persisted as `failed` and appear in metrics.
- **Recommended direction (not implemented):** Exclude dispatch-failed requests from recipient cooldown/daily-quota queries (e.g., join `sms_jobs` and only count requests whose job is `sent`/`delivered`/`queued`), or deliberately split an anti-hammer limiter from the delivered-OTP quota. If the current behaviour is intentional anti-abuse, document it and at least avoid counting failed dispatches against the 10/day delivered-OTP quota.

---

### GF-CORE-02 — P2 moderado — VERIFIED (known/open question from audit brief §6B, confirmed)
**A pre-send failure (`503 no_device` / `503 sending_disabled`) permanently wedges its `Idempotency-Key`, and the 503 message does not tell the caller to use a new key**

- **Where:**
  - `internal/service/service.go:342-355` (`replayIfExists`, `case "failed"` with `j.SentAt == nil` replays `503 no_device` / `503 sending_disabled` forever from the persisted job)
  - `internal/service/service.go:300-306` (fresh 503 errors carry message `"no hay teléfonos disponibles para enviar"` / `"el envío fue desactivado en el panel"`; unlike the 502 branch at line 354 there is no "usa una nueva Idempotency-Key")
  - `internal/store/otp_jobs.go:452-471` (failed job persisted with `failure_stage='dispatch'`)
- **Impact:** An idempotent client that retries the same `Idempotency-Key` after a transient `503 no_device` will receive `503` forever, even after phones come back online and even with the same payload. The caller has no hint in the 503 response that it must generate a new key. Only a caller that already followed the README's "use a new key" advice for 502 (the 503 docs do not say this) can recover. Combined with GF-CORE-01, retrying with a new key immediately then hits `429 cooldown`, so recovery is blocked for the cooldown window as well.
- **Reproduction / evidence:** `TestProbeFailedIdempotencyKeyStuck` in `internal/service/probe_service_test.go`:
  - key `stuck-1` fails `no_device`; dispatcher switched to `sent`; clock advanced 2 min; key `stuck-2` succeeds (`sent`), key `stuck-1` replayed again returns `503 no_device` and does not dispatch again (`calls=2` total, only the two first-time keys).
  - Observed:
    ```
    replay of failed key after recovery: no_device: no hay teléfonos disponibles para enviar (calls=2)
    503 message does not mention Idempotency-Key: "no hay teléfonos disponibles para enviar"
    --- PASS: TestProbeFailedIdempotencyKeyStuck (0.02s)
    ```
- **Recommended direction (not implemented):** Decide policy explicitly: either (a) release/allow retry of the idempotency key when the stored job failed in `dispatch` stage (since no SMS left the server) — e.g. mark/retire the key or delete/retry the request under the same key, or (b) keep the key terminal but clearly document and include "usa una nueva Idempotency-Key" in 503 responses and README, and communicate it to the client app. Do not silently change idempotency semantics without a test covering concurrent/repeated replays.

---

### GF-CORE-03 — P2 moderado — VERIFIED at store level (production trigger reasoned from protocol/worker replay)
**`ExpireStale` fails queued jobs that already have a committed/started (or even just-reported-sent) attempt; late `job_sent` / delivery replays are then discarded, losing cost/metrics and returning `otp_unavailable` for an SMS that may have been delivered**

- **Where:**
  - `internal/store/otp_jobs.go:499-525` (`ExpireStale`: lines 502-507 fail all open attempts for expired queued jobs; lines 508-513 mark *all* queued jobs for expired OTPs `failed/dispatch/expired`; lines 514-518 mark OTP `failed`)
  - `internal/store/otp_jobs.go:407-416` (`MarkAttemptSent` only updates `WHERE status NOT IN ('sent','failed')`; attempts already failed by `ExpireStale` return `false`)
  - `internal/store/otp_jobs.go:426-448` (`MarkJobSent` only transitions `WHERE status = 'queued'`; returns `false` after expiry sweep)
  - `internal/store/otp_jobs.go:474-495` (`MarkJobDelivered` / `MarkJobDeliveryFailed` require `status='sent'`)
  - `internal/pool/manager.go:580-614` (`markSent` ignores the `MarkAttemptSent` boolean and returns early if `job.Status != "queued"` at line 593), `internal/pool/manager.go:674-720` (`applyDelivery` retries only while job is `queued`)
  - `internal/pool/protocol.go:39-49,51-58` (`OutcomePending`; `DispatchRequest.ExpiresAt`)
- **Impact / failure chain:**
  1. Dispatch commits an attempt (`job_commit` queued to worker) shortly before/at expiry, or after an ambiguous result (disconnect/timeout after commit) leaves the job `queued` (pool returns `OutcomePending`, HTTP 202).
  2. The worker actually sends the SMS (or does so before dying/going offline), then reconnects later (worker replays terminal states for 24 h per README) and sends `job_sent`/`job_delivered`.
  3. Meanwhile `ExpireStale` (every 20 s in `pool.Run`) sees OTP `expires_at <= now`, marks the attempt `failed/expired`, the job `failed/dispatch/expired` (cost NULL, `sent_at` NULL), and the OTP `failed`.
  4. On reconnect, `handleUnrouted`/`markSent` cannot record the SENT: `MarkAttemptSent` returns `false`, `MarkJobSent` returns `false`; `applyDelivery` returns because job is no longer `queued`; later `MarkJobDelivered` returns `false`.
  5. Result: user may have received a valid SMS with the code, but `POST /v1/otp/verify` returns `409 otp_unavailable` (`status=failed`); the dashboard/metrics show dispatch-failed job and **0 cost** (spend and quota accounting under-count the real SMS); delivery receipt is lost.
  6. Additional race: even when `job_sent` arrives before expiry, `markSent` executes `MarkAttemptSent` and `MarkJobSent` as separate statements/transactions; `ExpireStale` can run in between and fail the still-`queued` job, so the same loss occurs (attempt=`sent`, job=`failed/dispatch`, no cost snapshot).
  7. The protocol/design explicitly says after commit the outcome is ambiguous and must not be reassigned; `ExpireStale` currently treats committed attempts as definitely-unsent dispatch failures.
- **Reproduction / evidence:** `TestProbeExpireStaleCommittedAttempt` in `internal/store/probe_expiry_test.go`:
  - Creates OTP (`ExpiresAt=now+30s`), job queued, attempt; marks accepted → committed → started; advances clock 31s; calls `ExpireStale`.
  - Then simulates late worker SENT and DELIVERED through store APIs.
  - Observed output:
    ```
    after ExpireStale: otp=failed job=failed failure_stage=dispatch failure_code=expired att=failed
    late SENT: MarkAttemptSent=false MarkJobSent=false -> otp=failed job=failed cost_cup=<nil> sent_at=<nil>
    late DELIVERED: MarkJobDelivered=false -> job=failed delivered_at=<nil>
    --- PASS: TestProbeExpireStaleCommittedAttempt (0.02s)
    ```
- **Recommended direction (not implemented):** In `ExpireStale`, only fail queued jobs whose attempt was never committed/started (or leave committed/started ambiguous jobs open for late SENT and possible delivery); alternatively make `MarkJobSent` able to transition an expired-dispatch-failed job to `sent` (with cost snapshot) when a valid late SENT arrives, and allow delivery receipts to reconcile it. Ensure `ExpireStale` does not overwrite an attempt/job that has already recorded SENT (transactional re-check). Add tests for: expired OTP + committed/started attempt + late SENT/DELIVERED; `markSent` racing with `ExpireStale`.

---

### GF-CORE-04 — P2 moderado — VERIFIED
**`MaxEffectiveSMSCost` counts cost overrides from every SIM row, including inactive, absent, or app-ineligible SIMs, causing false `app_budget_exceeded` / `global_budget_exceeded` (429) for valid sends**

- **Where:**
  - `internal/store/cost.go:29-42` (`MaxEffectiveSMSCost`: starts with global estimate then loops `ListAllSims` and takes max `EffectiveSMSCost(settings, sim)` with no filter)
  - `internal/store/devices.go:413-428` (`ListAllSims` returns every SIM)
  - `internal/pool/manager.go:274-306` (actual routing eligibility: active, present, device active+online, tariff tier/cross-app fallback)
  - `internal/service/service.go:222-238` (budget checks use `maxCost` for both app and global projections)
- **Impact:** Budgeted apps can be completely blocked (`429 app_budget_exceeded` or `global_budget_exceeded`) by a SIM that can never be selected for that app:
  - an inactive or absent SIM with a high override (e.g. production Redmi 8 SIM 2 is configured but inactive; an admin editing its tariff to test it would silently block all budgeted apps),
  - another app's titular SIM when `allow_cross_app_fallback=false`,
  - SIMs on paused/revoked/offline devices.
  Even when the app's only eligible SIM costs 1 CUP and the budget is 50 CUP, a 100 CUP override on an unreachable SIM makes every send fail with 429. The dashboard explicitly exposes per-SIM overrides, so this is a realistic configuration trap.
- **Reproduction / evidence:** `TestProbeInactiveSIMOverrideBlocksBudget` in `internal/service/probe_budget_test.go` (+ `probe_budget_helpers_test.go`):
  - Fixture: global 1 saldo × 1 CUP = 1 CUP/SMS; app has 50 CUP daily budget and its own active titular SIM at 1 CUP. Adds a second device with a SIM configured inactive/absent (`IsActive=false`, `IsPresent=false`) and overrides saldo=1, CUP=100. `allow_cross_app_fallback=false`.
  - Result: `send` returns `app_budget_exceeded` (429), even though the only routable SIM costs 1 CUP.
  - Observed output:
    ```
    inactive sim id=3 active=false present=false override=100
    send with 50 CUP budget and only 1-CUP eligible SIM: app_budget_exceeded: la app alcanzó su presupuesto diario
    --- PASS: TestProbeInactiveSIMOverrideBlocksBudget (0.02s)
    ```
- **Recommended direction (not implemented):** Compute the reservation cost from SIMs actually eligible (or potentially eligible) for the requesting app under current settings (active, present, online/active device, tier allowed by `allow_cross_app_fallback`), or at minimum ignore inactive/absent SIMs; alternatively use the effective cost of the tariff tiers the app can route through. Keep the global-budget conservative reservation but filter to routable SIMs. Add tests with inactive SIM override and cross-app-ineligible override.

---

### GF-CORE-05 — P3 menor — VERIFIED
**`DayBounds` produces wrong day windows on the DST spring-forward day (America/Havana): 23-hour buckets shifted one hour early and an hour of the local day not covered by any bucket**

- **Where:**
  - `internal/store/settings.go:183-191` (`DayBounds`: `start := time.Date(y,m,d,0,0,0,0,loc)`; `end := start.AddDate(0,0,1)`)
  - Same pattern replicated in dashboard metrics: `web/handlers_metrics.go:71-72` and `web/handlers_metrics.go:107-108`
  - Consumers: `internal/service/service.go:166-168` (recipient daily quota, app/global quota, app/global budget), `internal/pool/manager.go:262-264` (SIM daily limit usage), metrics.
- **Impact:** In Cuba (`America/Havana`) DST starts at 00:00 local → 01:00 (2026-03-08 is the second Sunday of March in 2026). Go normalizes the nonexistent local midnight `2026-03-08 00:00` to `2026-03-07 23:00-05:00`, and `AddDate(0,0,1)` from a non-midnight time lands at 23:00. Verified consequences:
  - Bucket for 2026-03-07 is `[00:00-05, 23:00-05)` = 23 h (last hour of Mar 7 is attributed to Mar 8).
  - Bucket for 2026-03-08 is `[2026-03-07 23:00-05, 2026-03-08 23:00-04)` = 23 h (starts at local Mar 7 23:00; ends one hour before the true local end of Mar 8).
  - The local hour `2026-03-08 23:00–24:00` (`2026-03-09 03:00–04:00 UTC`) is in **no day bucket** at all; Mar 9 bucket starts at `2026-03-09 00:00-04` (`04:00 UTC`).
  - In `Settings.DayBounds(now)` for a send at local Mar 8 23:30, `now >= end`, so jobs sent during 23:00–24:00 are not counted in today's usage: app/global SMS quotas and CUP budgets reset one hour early; SIM daily limit usage resets early; recipient daily quota bucket resets early/shifts; metrics buckets misattribute and omit an hour. (DST fall-back Nov 1 is correct: 25 h bucket.)
- **Reproduction / evidence:** `TestProbeDST` in `internal/store/probe_dst_test.go`:
  ```
  t=2026-03-08T12:00:00-04:00 -> start=2026-03-07T23:00:00-05:00 end=2026-03-08T23:00:00-04:00 hours=23.00
  t=2026-11-01T12:00:00-05:00 -> start=2026-11-01T00:00:00-04:00 end=2026-11-02T00:00:00-05:00 hours=25.00
  t=2026-03-07T12:00:00-05:00 -> start=2026-03-07T00:00:00-05:00 end=2026-03-07T23:00:00-05:00 hours=23.00
  time.Date(2026-03-08 00:00) = 2026-03-07T23:00:00-05:00 (unix 1772942400)
    AddDate(0,0,1) = 2026-03-08T23:00:00-04:00
  --- PASS: TestProbeDST (0.00s)
  ```
- **Recommended direction (not implemented):** Compute both `start` and `end` explicitly for local dates, handling nonexistent local midnight (e.g., start = earliest instant whose local date is D; for Cuba spring-forward that is 01:00 local) and end = earliest instant of next local date; avoid deriving `end` via `AddDate` from a normalized time. Apply the same helper to `web/handlers_metrics.go` metrics range/series. Add DST tests for both spring-forward and fall-back, including the 23:00–24:00 local hour on transition day.

---

### GF-CORE-06 — P3 menor — VERIFIED
**Template validation does not account for runtime digits / `{minutes}` width: a template accepted by the dashboard can fail every send with HTTP 500 `template_invalid` after changing global OTP digits or using a long TTL (global or app override)**

- **Where:**
  - `internal/otp/otp.go:266-284` (`ValidateTemplate` validates a rendering sample with `strings.Repeat("0", codeDigits)` and hardcoded `minutes=5`)
  - `internal/store/templates.go:23-41` (validation uses the *current* `settings.OTPCodeDigits` only at create/update time)
  - `internal/service/service.go:241-252` (send uses current global `settings.OTPCodeDigits` and `settings.EffectiveTTL(&app)` then `RenderTemplate`, returning HTTP 500 `template_invalid` if >160)
  - `internal/store/settings.go:131-158` (`UpdateSettings` does not re-validate existing templates after changing digits/TTL); `internal/store/apps.go:129-154` (`UpdateApp` likewise for TTL override)
- **Impact:** A template near the 160-char single-segment limit that was valid when saved can become permanently unusable at send time:
  1. **Digits change:** template saved when `otp_code_digits=4` renders 158 chars (valid), then admin raises digits to 8 → 162 chars → every send for that purpose returns `500 template_invalid` until template is edited.
  2. **TTL/minutes width:** `ValidateTemplate` samples `{minutes}` as `5` (one digit), but runtime minutes = `(ttl+59)/60`; with TTL ≥ 600 s (e.g. 3600 s) `{minutes}` becomes `10..60` (two digits), adding one character. A template that validates at exactly 160 chars becomes 161 at send → `500 template_invalid`. A global TTL change or per-app TTL override (30–3600 allowed) can trigger this even if digits never change.
- **Reproduction / evidence:** `TestProbeTemplateDigitsChangeBreaksSends` and `TestProbeTemplateMinutesValidationMismatch` in `internal/service/probe_service_test.go`:
  ```
  body len=160 sample(after 4-digit code)=158 sample(after 8-digit code)=162
  send after digits change: template_invalid: la plantilla no produce un SMS válido: el SMS ocupa 162 caracteres y el máximo es 160 (1 segmento)
  template body len=168; ... rendered with code6+minutes5=160; with code6+minutes60=161
  send with TTL=3600: template_invalid: la plantilla no produce un SMS válido: el SMS ocupa 161 caracteres y el máximo es 160 (1 segmento)
  ```
  (Both probes pass. No OTP/job row is created because rendering fails before insert, so the API returns 500 without sending.)
- **Recommended direction (not implemented):** Validate templates against the maximum runtime widths (`digits=settings.OTPCodeDigits`, `minutes` up to 2 digits / 60) at creation/update, and/or re-validate all templates when `otp_code_digits`/TTL settings change; alternatively make the runtime render error a clear validation warning surfaced in the dashboard. Add tests for digits change and TTL override near the 160-char limit.

---

### GF-CORE-07 — P3 menor — VERIFIED
**`{minutes}` in the SMS body rounds TTL up to whole minutes, so short TTLs overstate expiry (e.g. 30 s → "1 min", 90 s → "2 min")**

- **Where:**
  - `internal/service/service.go:248` (`minutes := (ttl + 59) / 60`)
  - `internal/otp/otp.go:253-263` (`RenderTemplate` clamps `<1` to 1 and substitutes `{minutes}`)
- **Impact:** User-visible SMS text disagrees with actual `expires_at` for TTLs not divisible by 60 (TTL range is 30–3600 s): 30 s says 1 min (100% overstatement), 90 s says 2 min. This can confuse users/apps relying on the SMS text for expiry expectations. Verified with both global and app override TTLs.
- **Reproduction / evidence:** `TestProbeTTLMinutesRounding` in `internal/service/probe_service_test.go`:
  ```
  TTL=90s rendered body: "KHouse: tu codigo es 614049. Vence en 2 min."
  TTL=30s rendered body: "KHouse: tu codigo es 193813. Vence en 1 min."
  ```
- **Recommended direction (not implemented):** Either round down (`ttl/60`, min 1) for display and document that TTLs <60 s display 1 min, or restrict TTL settings to multiples of 60 s, or format seconds/minutes accurately (e.g. `ttl < 60` seconds wording) if product wants exactness. Add test.

---

### GF-CORE-08 — P3 menor — VERIFIED
**Empty timezone is accepted and saved as UTC instead of being rejected, silently moving daily windows away from `America/Havana`**

- **Where:**
  - `internal/store/settings.go:63-65` (`time.LoadLocation(in.Timezone)`; Go returns `UTC, nil` for `""`)
  - `web/handlers_settings.go:56` (admin form passes `strings.TrimSpace` of timezone field, empty allowed)
  - `internal/store/settings.go:37-43` (`Location()` uses timezone; empty → UTC)
- **Impact:** Clearing/blanking the timezone field in the settings form saves successfully with `timezone=""`; `Location()` returns UTC, shifting daily quota/budget/SIM-limit/metrics day boundaries by 4–5 hours relative to Havana. The error message "zona horaria inválida" is never shown for empty input. (Low likelihood but silent and affects daily limits.)
- **Reproduction / evidence:** `TestProbeEmptyTimezoneAccepted` in `internal/store/probe_tz_test.go`:
  ```
  UpdateSettings(Timezone="") => err=<nil> saved="" loc=UTC
  --- PASS: TestProbeEmptyTimezoneAccepted (0.02s)
  ```
- **Recommended direction (not implemented):** Reject empty/whitespace timezone in `ValidateSettings`, or default empty to the documented default (`America/Havana`) explicitly; test.

---

### GF-CORE-09 — P3 menor — VERIFIED (absence of purge verified)
**No retention/purge for `otp_requests`, `sms_jobs`, or `sms_attempts`: unbounded growth and indefinite PII retention**

- **Where:**
  - `internal/store/migrations/0001_init.sql:109-178` (tables and indexes; no partition/TTL mechanism)
  - `internal/store/otp_jobs.go:499-525` (`ExpireStale` only changes statuses, never deletes rows)
  - `internal/pool/manager.go:77-95` (`Run` only runs `closeStale` + `ExpireStale`; no purge job)
  - Repository-wide search for `DELETE FROM` in Go code finds only `sessions` (`internal/store/admins.go:102,118,146,157`), `apps` (`internal/store/apps.go:180`), and `sms_templates` (`internal/store/templates.go:131`). No cleanup of OTP/job/attempt rows.
- **Impact:** OTP requests (phone, purpose, reference, status, timestamps), SMS jobs (recipient, cost, failure data), and attempts (raw carrier result codes) accumulate forever. For a personal OTP service volume is low (e.g. 10 OTP/day/recipient → tens of thousands of rows/year, well under 500 MB for a long time), so this is not an immediate outage risk, but there is no documented retention policy, no way to delete failed test rows via UI, and PII is kept indefinitely. Production brief already notes failed test requests remain persisted and no UI exists to delete test data.
- **Recommended direction (not implemented):** Add a documented retention policy and periodic purge job (e.g. delete or anonymize `otp_requests`/`sms_jobs`/`sms_attempts` older than N days/months, with an explicit test/audit retention window), or a safe admin cleanup tool with confirmation/backup. Keep aggregate cost rows if historical spend is needed.

---

### GF-CORE-10 — P3 menor — VERIFIED behaviour (design/semantics question from brief §6E)
**`Metrics.VerifyRate()` includes pre-send failed requests in the denominator, so verification rate under-reports successful OTP delivery (production 60% vs 100% of sent OTPs)**

- **Where:**
  - `internal/store/queries.go:30-36` (`VerifyRate = Verified / Requests`)
  - `internal/store/queries.go:45-56` (`Requests` counts all `otp_requests` created in range regardless of whether the SMS job failed in dispatch)
  - `internal/store/queries.go:73-81` (`DispatchFailed` reported separately, but not excluded from `Requests`)
- **Impact:** A request that failed dispatch (`503 no_device`, never sent) is counted as a request in the funnel and depresses the verification rate. In production per brief §2, 5 requests / 3 verified = 60%, while all 3 requests whose SMS was sent were verified. In the probe, 1 dispatch-failed + 1 sent+verified gives `Requests:2 Verified:1`, `verify_rate=0.50` despite 1/1 delivered OTPs verified. Whether this is a bug depends on the intended KPI ("of all accepted requests" vs "of sent OTPs"); the dashboard currently labels it as verification rate without separating failed sends. Flagged because the brief explicitly asks whether this is desired.
- **Reproduction / evidence:** `TestProbeMetricsVerifyRateIncludesFailedDispatch` in `internal/service/probe_service_test.go`:
  ```
  metrics: {Requests:2 Verified:1 Sent:1 Delivered:0 DeliveryFailed:0 DispatchFailed:1 Unconfirmed:1 CostSaldo:1 CostCUP:1} verify_rate=0.50 delivery_rate=0.00
  ```
  (Delivery rate 0 only because the fake dispatcher does not simulate DELIVERED receipts; the verified rate 0.50 is the point: 1 sent and verified, plus 1 dispatch-failed request in denominator.)
- **Recommended direction (not implemented):** Decide the KPI definition and align SQL/label: either compute verified/sent-eligible requests (exclude `failed` dispatch requests from denominator, or show both "tasa sobre enviados" and "tasa sobre solicitudes"), or document that `requests` includes failed dispatch attempts. Add a store test pinning the chosen semantics.

---

## Checked and found clean (coverage)

- **`internal/otp` primitives**
  - `GenerateCode` uses `crypto/rand` with rejection sampling above 250 (`b%10` uniform), 4–8 digit bounds enforced; `ValidCodeFormat` checks exact digit count and ASCII digits.
  - `HashCode` HMAC-SHA256 with domain-separated key and `requestID + 0x00 + code`; `SealCode`/`OpenCode` AES-256-GCM with random nonce and AAD=`requestID`; wrong request/secret fails; `ConstantTimeEqual` uses `hmac.Equal`.
  - `NormalizePhone` strips documented formatting (`00`→`+`, spaces, dashes, parens, dots, tabs), rejects invalid characters and non-E.164; tests validate bad inputs.
  - `ParsePrefixes`/`AllowedByPrefixes` normalization and empty-list rejection verified.
  - GSM-7 basic alphabet string matches GSM 03.38 basic table minus ESC (extension chars `€`, `[]{}|^~` etc. rejected); 160-char single-segment limit counts runes; newline/CR allowed; template validation requires `{code}`, allows only `{code}`/`{minutes}` placeholders, rejects stray braces; `{code}`/`{minutes}` replacement and trimming verified (except findings GF-CORE-06/07).
  - Token/key/pairing generation: 32-char base64url API keys (`ocp_live_`), 32-byte device tokens (`ocp_dev_`), session tokens, CSRF tokens, 8-symbol pairing code from a 32-character unambiguous alphabet (256/32 uniform); pairing normalization/hash consistent.
- **`internal/store` persistence / transactions**
  - Schema constraints: `otp_requests(app_id, idempotency_key)` unique; `sms_jobs.otp_request_id` unique (1:1 request↔job); attempt `(job_id, attempt_no)` unique; SIM `(device_id, slot)` unique; unique `phone_number`; single titular SIM per app partial unique index; status CHECK constraints; FKs with cascade/set-null; indexes cover OTP/job lookups and time ranges.
  - Migration runner records `schema_migrations`, applies each migration in a transaction.
  - `Secret` uses `INSERT OR IGNORE` + re-read (safe across concurrent first-use calls).
  - Single connection (`SetMaxOpenConns(1)`), WAL, `busy_timeout=5000`, `foreign_keys=1`, `synchronous=NORMAL`; no nested `s.*` queries inside `withTx` transactions observed (no single-connection self-deadlock found).
  - Store conditional transitions are idempotent: `MarkOTPVerified`, `RecordFailedOTPAttempt` (attempt increment + lock at max + ciphertext wipe), `MarkAttemptAccepted/Committed/Started/Failed/Sent`, `MarkJobSent/FailedDispatch/Delivered/DeliveryFailed`, `InsertOTPAndJob` atomic, `CreateAttempt` sequential attempt numbers; `MarkJobDeliveryFailed` preserves `sent_at`/cost; delivered job cannot become failed.
  - `UpdateSim` validations, cost override rounding/range, titular transfer clears previous titular inside transaction, duplicate phone maps to `ErrConflict`; `ApplyTelemetry` clamps battery/signal, preserves admin SIM fields via upsert and skips SIM reconciliation when `Sims == nil`; pairing code expiry and single-use conditional update verified by existing tests.
  - Settings/apps validation rejects invalid prefixes/timezone names, TTL/digits/attempts/cooldown ranges, negative/NaN/Inf money; rounding on write; `GetSettings`/`UpdateSettings` round-trip.
  - Cost snapshots: `EffectiveSMSCost` per-SIM override precedence, `RoundMoney` at 4 decimals, `EstimatedSMSCost` global, `MarkJobSent` snapshots `cost_saldo`/`cost_cup` once; delivery failures keep cost; cost sums round; no duplicate charge on attempts (one job per OTP request). (Except findings GF-CORE-04/05 for budget/DST.)
  - `UsageInRange` sent+queued reservation logic and `service.Send` holding `sendMu` across re-check of idempotency, limit checks, and `InsertOTPAndJob`; existing concurrency tests (`TestQueuedJobsReserveQuotaAndBudget`) pass; transition queued→sent keeps total count stable, failed dispatch releases reservation, so I found no quota/budget overshoot race in single-process deployment. (Except GF-CORE-01/02/04 for failed-request recipient effects and ineligible SIM override.)
  - `ExpireStale` normal cases: pending OTP + queued job → failed/failed; pending OTP + sent/delivered job → expired only (sent job preserved); ciphertext cleared; delivered job never downgraded. (Except committed/started queued job race GF-CORE-03.)
  - `ListLogs` filters (app/status/date/query), pagination bounds, join columns; `Metrics` cohort/aggregates, delivery failed/unconfirmed arithmetic, `MetricsBySIM` grouping; `DeviceCounts` basics.
- **`internal/service` business flow**
  - Validation order matches README: app active → idempotency key length → purpose/reference → phone/prefix → replay/conflict → sending_enabled → template → cooldown/recipient daily → app quota → global limit → app budget → global budget; replay fingerprint normalized phone+purpose, same key/different payload → 409, same key returns same request without dispatch (outer + under-lock replay checks handle concurrent duplicate), conflicting concurrent keys verified.
  - `Verify`: app-scoped request lookup, `verified` idempotent (already valid flag), `locked` 429, `failed` 409 `otp_unavailable`, `expired` 410, lazy expiry reflection and persistence, constant-time HMAC compare, failed attempts increment with attempts_remaining, lock at max clears ciphertext, correct code after lock rejected; cross-app access 404; unknown request 404.
  - `GetRequestStatus`: app-scoped; reflects lazy expiry as `expired` before ticker persists; returns OTP status/send status/verified/purpose/expires_in.
  - `Send` wait semantics: waits up to `apiWait` or remaining TTL; sent→200 result, pending/timer/ctx-cancel→pending (HTTP 202); `no_device`/`sending_disabled`→503; other dispatch failures→502; dispatch continues after client timeout; replay of sent/delivered/failed-delivery returns sent; replay of pending returns pending; timer/channel buffering leaves no leaked goroutine block in pool (channel buffered 1).
  - `config.Load` env defaults/.env precedence, `PUBLIC_URL` trimming, `COOKIE_SECURE` explicit env vs https default, `ListenAddr`; `cmd/opencuotp` startup bootstrap admin/secret, manager run, HTTP timeouts, graceful shutdown signal handling (no functional defect found in scope).
  - Existing `go test -count=1 ./...` and `go vet ./...` pass on the copy with probes included.

## Summary

- **P0 blockers:** none found in core business logic scope.
- **P1 grave:** none found in core business logic scope.
- **P2 moderado (verified):** GF-CORE-01 (failed dispatch burns recipient cooldown/daily quota), GF-CORE-02 (503 wedged idempotency key + no guidance), GF-CORE-03 (`ExpireStale` vs committed/started/late-SENT state machine), GF-CORE-04 (ineligible SIM override blocks budgets).
- **P3 menor (verified):** GF-CORE-05 (DST spring-forward `DayBounds` off-by-one-hour/uncounted hour), GF-CORE-06 (template validation vs runtime digits/TTL minutes → 500 at send), GF-CORE-07 (`{minutes}` rounds TTL up), GF-CORE-08 (empty timezone accepted as UTC), GF-CORE-09 (no retention/purge), GF-CORE-10 (VerifyRate includes dispatch-failed requests — design question).
- **Repo state:** unmodified (`git status --porcelain` empty); probe code and logs only under `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-core*`.
