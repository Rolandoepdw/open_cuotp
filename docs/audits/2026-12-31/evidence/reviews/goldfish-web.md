# Goldfish web/dashboard audit — findings

- **Repo:** `C:\Rolando\AProjects\open_cuotp` (HEAD `a38a039`, read-only; no repo files modified or committed)
- **Auditor scope:** dashboard handlers, templates, HTMX partials/live refresh, JS, CSV, filters/pagination, form validation, metrics/funnel/rate and cost calculations/display, empty states, messaging, responsive inspection.
- **Excluded by instruction:** authn/authz, sessions/cookies/CSRF security properties, XSS/escaping security review, headers/CSP, passwords, rate limit security, secrets.
- **Method:** static review of `web/*.go` (excluding deep security review), `web/templates/*.html`, `web/static/js/app.js`, `web/static/css/app.css`, plus `internal/store/{queries,cost,settings,devices,apps,templates,otp_jobs}.go`, `internal/service/service.go`, `internal/otp/otp.go` for the data/formula contracts. Empirical probes were run in a throwaway copy at `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-web` using the existing `web/web_test.go` httptest helpers and a new probe test file `web/probe_audit_test.go` (all probes pass; outputs quoted below).
- **Production context used only from `docs/egm/audit-brief.md`:** configured rate 2 saldo × 5.5556 CUP = 11.11 CUP/SMS; current dashboard 5 requests / 3 verified / 3 sent / 3 delivered / 33.33 CUP.

All findings below are **VERIFIED** unless explicitly marked otherwise.

---

## WEB-01 — P1 — Any Settings/App/SIM save silently rounds 4-decimal money fields to 2 decimals

**Status:** VERIFIED
**Files:**
- `web/templates/settings.html:91,96,101,105-107,119-125`
- `web/templates/apps.html:201`
- `web/templates/device_detail.html:59,63`
- `web/format.go:73,119,130,144` (`formatFloat`, `CUP`, `CUPRaw`, `FloatPtr` all use `%.2f`)
- `web/handlers_settings.go:45-52,77-86`
- `internal/store/settings.go:100-103,131-137` (`RoundMoney` stores 4 decimals; the model/UI intentionally uses 4 decimals)

**Impact:**
The store and docs use 4-decimal money (`RoundMoney`, e.g. `saldo_price_cup = 5.5556` in production), but every editable money field is rendered rounded to 2 decimals and the form posts all fields back on every save. Saving *any* unrelated setting (e.g. toggling `sending_enabled` or editing cooldown) therefore rewrites the money values with the rounded values.

- Production rate 5.5556 CUP/saldo (proven by brief's 3 SMS → 33.33 CUP = 3 × 11.1112) is rendered in the `saldo_price_cup` input as `5.56`. The sidebar formula on the same page renders `2.00 × 5.56 CUP = 11.11 CUP`, which is internally inconsistent (2 × 5.56 = 11.12).
- Saving changes stored `saldo_price_cup` to `5.56` and effective cost/SMS from `11.11` to `11.12` CUP; future job snapshots and budgets use the altered rate.
- Same class of silent rounding:
  - `global_daily_budget_cup = 100.1234` renders `value="100.12"` and saves as `100.12`.
  - App `daily_budget_cup = 10.1234` renders `value="10.12"` and saves as `10.12`.
  - SIM override `sms_cost_saldo_override = 5.5556` renders `value="5.56"`, so saving any other SIM field rounds the override to `5.56`.
  - SIM override placeholder `Hereda: {{formatFloat ...}}` advertises the rounded global rate (`5.56`) instead of the real rate.
- Browser JS (`initCostPreview` in `web/static/js/app.js:154-171`) immediately replaces the server callout with the rounded-input result on load, masking the mismatch as 11.12 CUP.

**Repro / evidence:**
Probe `TestProbeSettingsRounding` sets `SMSPriceSaldo=2.0`, `SaldoPriceCUP=5.5556`, `GlobalDailyBudgetCUP=100.1234` and GETs `/settings`:

```
settings input saldo_price_cup="5.56"
settings input sms_price_saldo="2.00"
settings input global_daily_budget_cup="100.12"
rendered contains "1 SMS = 2.00 saldo = 11.11 CUP": true
rendered contains "5.56 CUP": true
rendered contains "11.11 CUP": true
after save: SMSPriceSaldo=2.0000 SaldoPriceCUP=5.5600 GlobalDailyBudgetCUP=100.1200 EstimatedSMSCost=11.1200
CONFIRMED: rate changed 5.5556 -> 5.56 on unrelated settings save
```

`TestProbeAppBudgetAndSimOverrideRounding`:

```
app budget input="10.12" (stored 10.1234)
sim override input="5.56" (stored 5.5556)
```

Command (in temp copy): `go test -count=1 -run 'TestProbeSettingsRounding|TestProbeAppBudgetAndSimOverrideRounding' -v ./web`

**Recommended direction:**
Render editable money fields with full stored precision (e.g. `strconv.FormatFloat(v, 'f', -1, 64)` or at least 4 decimals) rather than `%.2f`; keep display-only amounts at 2 decimals. Consider making the settings/app/SIM forms patch only submitted fields or add a regression test that round-tripping the rendered form does not change stored values.

---

## WEB-02 — P2 — Saved templates can become invalid at send time after a TTL / code-digits change or app TTL override (`500 template_invalid`)

**Status:** VERIFIED
**Files:**
- `internal/otp/otp.go:235-284` (`ValidateRenderedText` enforces 160 chars; `ValidateTemplate` validates a sample with `strings.Repeat("0", codeDigits)` and fixed `minutes = 5`)
- `internal/service/service.go:241-252` (actual send renders with current settings digits and `(ttl+59)/60` minutes; failure returns HTTP 500 `template_invalid` before creating any request/job)
- `web/static/js/app.js:98-129` (preview hardcodes `000000` and `5`, so it ignores configured digits/TTL/app override)
- `web/templates/apps.html:127,179-186` (app TTL override 30–3600 s; copy says max 160 chars)
- `web/templates/settings.html:49-56` (global TTL 30–3600 s, digits 4–8; no warning that changing them can invalidate existing templates)
- `internal/store/settings.go:66-73`, `internal/store/apps.go:33-38`

**Impact:**
Template validation is only performed at save time with a 6/`codeDigits`-digit code and `minutes=5`. After saving a template that is exactly 160 rendered characters under the current sample, changing:

- global `otp_ttl_seconds` from one that renders a 1-digit minute count (e.g. 300 s → `{minutes}` = "5", 1 char) to ≥600 s (`{minutes}` = "10", 2 chars), or
- global `otp_code_digits` 6 → 8 (+2 chars), or
- an app's TTL override to ≥600 s,

makes every subsequent `POST /v1/otp/send` for that app/purpose return **HTTP 500 `template_invalid`**. Nothing warns at configuration time, the template editor still passes/previews it with the hardcoded sample, and no OTP request/job is created (so it does not even show up in logs/metrics). A single admin settings change can break a production app (KHouse) until each template is shortened.

**Repro / evidence:**
`TestProbeTemplateBreaksAfterTTLChange`: template body = 153 `a` + `{code}{minutes}` (rendered at 6 digits/5 min = 160 chars) is accepted:

```
template saved OK (rendered sample len=160 with 6-digit code + minutes=5)
send before TTL change: HTTP 503 body=map[error:no_device ...]
send after app TTL=600 (minutes 10): HTTP 500 body=map[error:template_invalid message:la plantilla no produce un SMS válido: el SMS ocupa 161 caracteres y el máximo es 160 (1 segmento)]
CONFIRMED: saved template becomes invalid after app TTL override; send returns 500 template_invalid
```

`TestProbeTemplateDigitsBoundary`: same 160-char template, change global `OTPCodeDigits` 6 → 8:

```
send after OTPCodeDigits 6->8: HTTP 500 body=map[error:template_invalid message:la plantilla no produce un SMS válido: el SMS ocupa 162 caracteres y el máximo es 160 (1 segmento)]
CONFIRMED: saved template becomes invalid after OTPCodeDigits change
```

Command: `go test -count=1 -run 'TestProbeTemplateBreaksAfterTTLChange|TestProbeTemplateDigitsBoundary' -v ./web`

**Recommended direction:**
Validate templates against the worst-case rendering for the app/global settings (max code digits, max plausible minutes digits, or the app's effective TTL) and/or re-validate/warn when settings or app overrides change; use the real effective digits/TTL in the JS preview. Reject settings/overrides that would invalidate existing templates, or make template validation reserve room for the widest possible `{minutes}`/`{code}`. (No fix implemented here.)

---

## WEB-03 — P2 — POST handlers return revealed API keys / pairing codes directly (no PRG); refresh re-executes and invalidates the secret just shown or duplicates records

**Status:** VERIFIED
**Files:**
- `web/handlers_apps.go:83-91` (`handleAppCreate` renders `page_app_detail` with 200)
- `web/handlers_apps.go:163-179` (`handleAppRotateKey` renders new key with 200)
- `web/handlers_devices.go:144-159` (`handleDeviceCreate` renders pairing QR with 200)
- `web/handlers_devices.go:224-246` (`handleDevicePairingCode` renders new code with 200)
- `internal/store/migrations/0001_init.sql:43-55,68-86` (no unique name constraints on apps/devices)

**Impact:**
After creating an app (shown API key), rotating an API key, creating a device, or generating a pairing code, the browser URL remains the POST endpoint and the response is the 200 HTML page. Reload / back-forward re-submits the POST (browsers prompt, but users routinely confirm):

- Refreshing `POST /apps/{id}/rotate-key` rotates the key **again**, immediately invalidating the key the admin just copied to configure their backend (the page then shows yet another key). Any backend updated with the first key gets 401.
- Refreshing `POST /apps` creates a second app with the same name and a new key (apps have no unique name constraint), and loses the first key reveal.
- Refreshing `POST /devices` creates a duplicate device and a new pairing code.
- Refreshing `POST /devices/{id}/pairing-code` issues a new code, invalidating the QR/code currently being scanned.
- The URL is also not bookmarkable/gettable (GET on the POST-only path falls to the 404 page).

**Repro / evidence:**
`TestProbeNonPRGRotateAndCreate`:

```
POST /apps -> status=200 finalURL=http://127.0.0.1:.../apps
apps before=0 after first POST=1
after repeating POST (refresh): apps=2 keyChanged=true
CONFIRMED: repeating POST /apps creates a duplicate app (no unique name constraint)
POST rotate-key -> status=200 url=/apps/x/rotate-key key1 prefix=ocp_live_J
using rotated key k1 immediately: HTTP 404 body={"error":"request_not_found",...}   (valid key)
repeating rotate-key (refresh): status=200 keyChanged=true
using previously shown key k1 after refresh: HTTP 401 body={"error":"invalid_api_key",...}
CONFIRMED: refresh re-executes POST and invalidates the API key just shown
```

Command: `go test -count=1 -run 'TestProbeNonPRGRotateAndCreate' -v ./web`
(Standard browser behavior: confirmed by re-issuing the same POST, which is what reload does.)

**Recommended direction:**
Use POST-redirect-GET for these actions: store the one-time plaintext key / pairing code / QR in a short-lived server-side flash (or URL-safe one-time token) and redirect to `GET /apps/{id}` or `GET /devices/{id}` which consumes and displays it once; or render a non-resubmittable confirmation page via 303 + PRG. At minimum make repeated rotate/create requests idempotent or require an explicit confirm token.

---

## WEB-04 — P2 — Expired session during HTMX polling swaps the full login page into the live region instead of redirecting

**Status:** VERIFIED (server behavior reproduced; HTMX redirect-follow/swap is standard behavior of the bundled htmx 2.0.4)
**Files:**
- `web/server.go:327-343` (`requireAdmin` → 303 `/login` when cookie missing/expired)
- `web/server.go:104,119,122` (partial routes use `requireAdmin`)
- `web/templates/overview.html:22`, `web/templates/devices.html:13`, `web/templates/device_detail.html:6` (`hx-get`, `hx-swap="innerHTML"`, `hx-trigger="every 5s"`)
- `web/templates/login.html:1-58`

**Impact:**
When the 7-day session expires (or is logged out in another tab) while Overview / Teléfonos / device detail is open, the 5-second HTMX poll calls the partial, gets a 303 to `/login`, follows it, receives the full login page (HTTP 200) and swaps that HTML into `#overview-live` / `#devices-live` / `#device-live`. The dashboard becomes a broken hybrid (login markup injected inside the panel, login-specific CSS classes absent from the dashboard body), polling continues every 5 s, and there is no clean redirect to `/login`. User must manually reload/navigate.

**Repro / evidence:**
`TestProbeSessionExpiredPartial`:

```
GET /partials/overview unauthenticated: status=303 Location="/login"
following redirect: final status=200 first bytes="<!doctype html> <html lang=\"es\"> <head> <meta charset=\"utf-8\"> <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"> <title>Entrar · OpenCuOTP</title> ..."
```

Command: `go test -count=1 -run 'TestProbeSessionExpiredPartial' -v ./web`

**Recommended direction:**
For requests that are HTMX partials (e.g. `HX-Request: true` or path prefix `/partials/`), return `401` with `HX-Redirect: /login` (or 200 with `HX-Redirect` header; htmx handles both) instead of a 303 HTML redirect, so htmx performs a full-page redirect. Alternatively disable polling via response header when unauthenticated.

---

## WEB-05 — P3 — Overview reports SIMs as "listas"/"activas" even when they cannot send (device paused/revoked/offline, SIM absent)

**Status:** VERIFIED
**Files:**
- `web/handlers_overview.go:61-72` (`activeSims` = `PhoneNumber != nil && *PhoneNumber != "" && IsActive`; ignores `IsPresent`, device status, online state, quota)
- `web/templates/overview.html:6-7` (hero "N SIM activas"), `:129-135` ("SIM listas" with green dot), `:150-167` ("Configura una SIM" step marked done)

**Impact:**
The overview status panel gives a green "SIM listas" indicator and marks onboarding step 3 done while the only SIM is on a paused/revoked/offline phone or is absent (no signal). Service selection requires device active + online + SIM active + present + number + quota/interval; the overview therefore overstates ready capacity. In the probe: paused device, SIM `present=false`, active with number → "SIM listas" = 1.

**Repro / evidence:**
`TestProbeOverviewActiveSims`:

```
device=paused, sim present=false, sim active=true -> overview 'SIM listas' value="1"
hero shows 'SIM activas': true
```

**Recommended direction:**
Distinguish "SIM configurada/activa" from "SIM lista para enviar" (active + present + number + device active/online + usage below limit) or compute readiness for the status dot/label.

---

## WEB-06 — P3 — Logs inverted date range silently swaps data but leaves inverted fields/URL; filter warnings displayed under "No se pudo completar"

**Status:** VERIFIED
**Files:**
- `web/handlers_logs.go:58-82` (swaps `fromDay`/`toDay` at lines 72-77 but never updates `f.From`/`f.To`; warning only says "no puede ser posterior")
- `web/handlers_metrics.go:56-63` (metrics does update `f.From`/`f.To` and says "se intercambiaron")
- `web/templates/layout.html:113-116` (`inline_error` heading is always "No se pudo completar")
- `web/templates/logs.html:3,29-34`, `web/templates/metrics.html:3,13-19`

**Impact:**
For `/logs?from=2026-12-31&to=2026-12-20` the query results use the swapped range (Dec 20–31) and an error alert says "La fecha desde no puede ser posterior a la fecha hasta.", but the inputs still display Desde=2026-12-31 / Hasta=2026-12-20 and all pagination URLs preserve the inverted values (re-swapping on every request). The admin cannot tell what range was actually queried. Additionally, non-fatal filter warnings (swapped dates; metrics 92-day clamp, `handlers_metrics.go:146-149`) are rendered inside the error component headed "No se pudo completar", although the page loaded data successfully.

**Repro / evidence:**
`TestProbeLogsInvertedDates`:

```
form from="2026-12-31" to="2026-12-20"
warning shown: true
parseLogFilters: From=2026-12-31 To=2026-12-20 FromMs=1797742800000 ToMs=1798779600000 warn="La fecha desde no puede ser posterior a la fecha hasta." (FromMs<ToMs=true)
```

**Recommended direction:**
Update `f.From`/`f.To` after swapping (as metrics does) and say "se intercambiaron"; render warnings in a non-error alert (e.g. `alert-warn`) distinct from real failures.

---

## WEB-07 — P3 — Logs page out-of-range page number shows misleading empty state and hides pagination

**Status:** VERIFIED
**Files:**
- `web/handlers_logs.go:136-148` (`Page` not clamped to `pages`; `HasPrev` true, `HasNext` false)
- `web/templates/logs.html:51` ("página {{.Page}} de {{.Pages}}"), `:54,97-101` (empty message "No hay registros con estos filtros"; pagination controls only rendered inside `{{if .Logs}}`)

**Impact:**
With 30 matching rows (2 pages), `/logs?page=99` renders "30 solicitudes · página 99 de 2", the empty-state "No hay registros con estos filtros / Prueba ampliar el rango..." (incorrect: records exist), and no pagination controls (so the user cannot click "← Anterior" from the empty page). The only way back is editing the URL or clicking Limpiar (which drops filters).

**Repro / evidence:**
`TestProbeLogsOutOfRangePage` with 30 seeded rows:

```
contains "página 99 de 2": true
contains "No hay registros con estos filtros": true
contains "30 solicitudes": true
```

**Recommended direction:**
Clamp `Page` to `pages` (or redirect to the last valid page) after computing `total`, or render a distinct "página fuera de rango" state with a link to page 1 / last page while keeping pagination visible.

---

## WEB-08 — P3 — Nonexistent `app` filter silently yields empty data while the UI says "Todas"/"Todas las apps"

**Status:** VERIFIED
**Files:**
- `web/handlers_logs.go:41-45`, `web/handlers_metrics.go:30-34` (accept any positive int without verifying it exists)
- `web/templates/logs.html:8-11` (no option matches → browser selects first option "Todas")
- `web/templates/metrics.html:8-11,32` (`SelectedAppName` stays empty → subtitle renders "Todas las apps"); `web/handlers_metrics.go:183-190`

**Impact:**
`/logs?app=9999` filters `o.app_id = 9999` and shows "0 solicitudes" while the App dropdown displays "Todas". `/metrics?app=9999` shows all KPIs at 0, empty "Por app", and subtitle "Todas las apps" (plus CSV export of zeros). A stale/deleted/typo app link looks like "no data for all apps" instead of "unknown app". (Metrics also exports `app=9999` to CSV.)

**Repro / evidence:**
`TestProbeLogsUnknownAppAndPlain404` and `TestProbeMetricsUnknownAppAndRate`:

```
logs?app=9999: contains '0 solicitudes'=true; option 'Todas' selected=true
metrics?app=9999 contains 'Todas las apps' subtitle: true
metrics?app=9999 contains 'Solo ': false
```

**Recommended direction:**
Validate that `app` exists; if not, ignore it (and/or show an explicit warning "app desconocida") consistently in logs/metrics/CSV, so the selected filter always matches the data.

---

## WEB-09 — P3 — Verification rate includes failed-dispatch requests; production shows 60 % where 100 % of sent SMS were verified; funnel omits dispatch failures

**Status:** VERIFIED (behavior); whether this is the desired product semantics is a decision for the owner (flagged in audit brief §6.E)
**Files:**
- `internal/store/queries.go:47-81` (`Requests` = all `otp_requests`, including `status='failed'` from failed dispatch; `Verified` = verified; `DispatchFailed` counted separately)
- `web/templates/overview.html:59-62` (`tasa Verified/Requests`), `:137-139` ("Fallidos al enviar hoy" listed separately)
- `web/templates/metrics.html:39-41` ("Solicitudes OTP: X verificadas · tasa Y%"), `:68-90` (funnel rows Solicitudes/Enviados/Entregados/Verificados, no "fallidos al envío" row; copy "De la solicitud creada al código verificado")
- `web/handlers_metrics.go:212-226` (CSV includes `fallidos_envio` column, so export is clearer than the funnel visual)

**Impact:**
In production's documented state (5 requests, 3 verified, 2 of the requests failed at dispatch with `no_device`), Overview/Metrics display "3 verificadas · tasa 60 %" and "Verificados 3 · 60 %", even though only 3 SMS were sent and all 3 were verified/delivered. The funnel shows Solicitudes 5 → Enviados 3 → Verificados 3 (60 % of requests), with no row explaining the 2 dispatch failures, so it reads as a 40 % verification drop-off caused by users. README's invariant says requests/verified are by `otp_requests.created_at`, so this is intentional cohort accounting, but the UI label and funnel do not distinguish "failed before sending" from "sent but not verified".

**Repro / evidence:**
`TestProbeMetricsUnknownAppAndRate` seeds 5 requests (3 verified/sent/delivered, 2 failed dispatch):

```
Metrics: Requests=5 Verified=3 Sent=3 Delivered=3 DispatchFailed=2 Unconfirmed=0 CostCUP=33.33 (verify rate=60.0%, sent/req=60.0%)
metrics page contains "tasa 60 %": true
metrics page contains "3 verificadas": true
```

**Recommended direction:**
Product decision: either (a) keep the cohort definition but show a "Fallidos al envío" funnel row and label the rate "sobre solicitudes creadas", optionally also showing "verificados / enviados"; or (b) exclude dispatch-failed requests from the verification-rate denominator. Add an explicit test documenting the chosen formula.

---

## WEB-10 — P3 — App-delete conflict toast leaks internal English sentinel prefix `conflict:`

**Status:** VERIFIED
**Files:**
- `internal/store/apps.go:177-179` (`fmt.Errorf("%w: la app tiene historial ...", ErrConflict)` → `"conflict: la app ..."`)
- `web/handlers_apps.go:192-195` (`redirectErr(..., err.Error())` without unwrapping)
- `web/templates/layout.html:103-108` (toast prints `{{.FlashErr}}`)

**Impact:**
Deleting an app that has OTP history redirects to `/apps/{id}?err=conflict%3A+la+app+tiene...` and the error toast displays `conflict: la app tiene historial de OTP y no se puede eliminar; desactívala` — an internal English sentinel string in a Spanish UI (other handlers map `ErrConflict` to friendly text, e.g. `handlers_apps.go:209-211`, `handlers_devices.go:349-351`).

**Repro / evidence:**
`TestProbeAppDeleteConflictMessage`:

```
delete with history: status=200 finalURL=http://127.0.0.1:.../apps/1?err=conflict%3A+la+app+tiene+historial+de+OTP+y+no+se+puede+eliminar%3B+desact%C3%ADvala
toast contains 'conflict:': true
```

**Recommended direction:**
Map `errors.Is(err, store.ErrConflict)` in `handleAppDelete` to a clean Spanish message (or strip the sentinel before flashing).

---

## WEB-11 — P3 — HTMX live refresh leaves topbar/sidebar status, clock, and device SIM config cards stale until full reload

**Status:** VERIFIED (code inspection)
**Files:**
- `web/templates/layout.html:56-70` (sidebar `OnlineCount`, `.clock` `{{.TF.TodayLabel}}`, `live-pill` are rendered once outside any `hx-get` region)
- `web/templates/overview.html:22` (only `#overview-live` is polled every 5 s)
- `web/templates/devices.html:13` (only `#devices-live` is polled)
- `web/templates/device_detail.html:6-8,19-84` (only the top `device_live` panel is inside `#device-live`; the SIM configuration cards, "Detectada/Sin SIM"/"Activa" chips, usage, pairing panel and phone settings are outside it)

**Impact:**
- When a phone connects/disconnects while Overview or Teléfonos is open, the content updates but the sidebar ("N teléfonos en línea"), topbar online pill ("En vivo"/"Sin teléfonos") and clock stay frozen at page-load values until a manual reload (the clock never ticks).
- On a device detail page opened before the worker connects/reports, the live panel eventually shows SIM signal, but the "Líneas del teléfono" section still says "Sin SIM reportadas todavía" and never shows the SIM forms until reload; presence/carrier/signal changes in the SIM cards are also not refreshed.
- The `hx-indicator="#live-dot"` on overview references a non-existent element (no-op, dead attribute).

**Recommended direction:**
Include the status chrome (or out-of-band swaps) in the polled partials, and move the SIM configuration/status list into a polled partial (or poll the whole relevant region); remove or implement `#live-dot`.

---

## WEB-12 — P3 — Invalid IDs on admin pages return plain-text Go 404 instead of the styled 404 page

**Status:** VERIFIED
**Files:**
- `web/server.go:165-178` (styled `page_not_found` only for unmatched routes)
- `web/handlers_apps.go:96-97,101-102,115-122,166-172,183-189,202-204,220-228,249-256` (`http.NotFound`)
- `web/handlers_devices.go:163-165,183-184,203-204,227-229,258-260,271-272,285-288,292-294` (`http.NotFound`)
- `web/handlers_logs.go:172-174` (`http.NotFound`)

**Impact:**
`GET /logs/otp_does_not_exist`, `GET /devices/9999`, bad `/apps/...` IDs, etc. render bare `404 page not found` text with no layout, nav, or back link, whereas `/no-such-page` renders the styled "Esta página no existe" page. Inconsistent UX and no way back other than browser back.

**Repro / evidence:**
`TestProbeLogsUnknownAppAndPlain404`:

```
GET /logs/otp_does_not_exist: status=404 body="404 page not found"
GET /devices/9999: status=404 body="404 page not found"
GET /no-such-page: status=404 styled404=true
```

**Recommended direction:**
Route admin 404s through the same `page_not_found` renderer (a small `s.notFound(w, r)` helper).

---

## Checked and clean / coverage notes

Items reviewed and found consistent, or minor/known limitations not counted as findings:

- **Metrics formulas vs state machine:** `store.Metrics` correctly separates jobs by `sent_at` (Sent/Delivered/DeliveryFailed/Cost snapshots), `Unconfirmed = Sent - Delivered - DeliveryFailed` clamped at 0, dispatch failures by `created_at`, and rounds money totals to 4 decimals; Overview/CSV/Metrics use the same `Metrics` result. Delivery-failed jobs retain `sent_at` and cost and are counted in spend and delivery-failure, not as unconfirmed. Cost snapshots are taken at `SENT` (`MarkJobSent`) and historical totals do not change when settings change.
- **CSV export:** UTF-8 BOM for Excel, correct Spanish headers, daily rows plus TOTAL, 4-decimal cost columns, date-validated filename and `Content-Disposition`, range clamping (92 days) and date swap behavior match the page; no CSV injection surface (only dates/numbers). (Only the unknown-app filter issue WEB-08 and the semantics in WEB-09 apply.)
- **Date range parsing/clamping (metrics):** invalid dates fall back with warnings, inverted dates are swapped and written back to `f.From`/`f.To`, max range 92 days clamps from-date; series loop covers all days inclusively; `RangeLabel` computes the end date from `ToMs-1` correctly.
- **Logs filters/pagination:** defaults (last 7 days to today), page size 25, total count, prev/next URLs preserve app/status/from/to/q, invalid status/app/page values are safely ignored, per-status filter mapping matches job/OTP statuses (note: "Fallido de envío" maps to job `failed` including delivery-stage failures — minor wording ambiguity, not filed as a separate defect), search strips phone separators and matches phone/reference/purpose/exact IDs.
- **Server-side form validation:** settings ranges (TTL 30–3600, digits 4–8, attempts 1–20, cooldown 0–86400, recipient max, global limits, prefixes, timezone, valid non-negative/non-NaN money) enforced in `ValidateSettings`; app overrides validated in `ValidateAppOverrides`; device name/max_inflight (1–10) and SIM limits (daily 1–100000, interval 0–3600, phone normalization/unique, active requires number, titular app existence/transfer) validated; template purpose/GSM-7/160-char/placeholder validation works for the current sample (the sample-vs-effective mismatch is WEB-02). Invalid input errors are shown via flash toast; server-side ranges back up HTML `min/max`.
- **Cost display (non-roundtrip):** settings initial callout (`1 SMS = 2.00 saldo = 11.11 CUP` for 2 × 5.5556) and effective SIM cost note (`11.11 CUP`) compute correctly from stored values; JS cost preview arithmetic matches server to 2 decimals for displayed inputs; SIM overrides and app/global budgets validate and effective-cost resolution (`EffectiveSMSCost`, `MaxEffectiveSMSCost`) works as documented.
- **Templates/escaping:** all user/database values rendered through `html/template`; flash messages and query-derived text escaped; JS is external and CSP-compliant (no inline handlers); template preview alphabet matches server GSM-7 basic alphabet and placeholder rules (sample values mismatch is WEB-02); copy buttons, confirm dialogs, toast auto-dismiss logic, and form `data-confirm*` wiring inspected.
- **Empty states:** present for apps list/detail templates, devices list/detail SIMs, overview devices/activity, logs filtered empty, metrics no-activity/empty breakdowns, CSV has no empty special-case needed; onboarding checklist appears when apps/devices/active SIM count is 0 (readiness caveat in WEB-05).
- **Live partial data:** previous Goldfish finding #7 remains fixed — `/partials/devices/{id}` reuses `deviceLives` with real settings, SIM views and today's usage; `/partials/overview` and `/partials/devices` render with real data; htmx outer poll containers are not swapped away so 5 s polling persists. (Staleness/interaction issues are WEB-04 and WEB-11.)
- **Responsive/mobile inspection (CSS):** breakpoints at 1120/860/560 px collapse detail/metrics grids, stat/KPI grids, forms, facts, filters, and activity rows; tables are wrapped in `.table-wrap` with horizontal scroll; chart in `.bars-scroll`; sidebar becomes horizontally scrollable top bar with labels hidden; images and buttons wrap; reduced-motion media query present. No functional breakage found from inspection (no real mobile browser/device test was performed).
- **Other dashboard hygiene:** masked phones in lists/overview/device cards and full numbers in SIM/log-detail admin views match `web/README.md` (SIM card header uses masked phone but full value is in the input); login page/404 page templates are standalone and styled; `pageSize`/pagination guards in store; `format.go` Spanish month/date/relative time/CUP/saldo/duration/rate formatting checked; 404 fallback for `/v1/`, `/ws/`, `/api/` returns JSON.
- **Known limitation noted by brief:** there is still no UI to delete test OTP records (e.g. the two production `no_device` test failures); deletion/retention is a data/ops concern, not a web-frontend defect.
- **Not in scope / not assessed here:** security (auth, session/cookie, CSRF, XSS/CSP, password, headers, rate limiting), worker WebSocket protocol, production environment/mutations, and Android UI. No repo files were edited; all probing was in `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-web` with `go test` against `httptest` servers and temporary SQLite DBs.
