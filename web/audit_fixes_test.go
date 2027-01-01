package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func auditSettingsForm(saldoPrice, smsPrice, budget string) url.Values {
	return url.Values{
		"sending_enabled": {"on"}, "allowed_prefixes": {"+535"}, "timezone": {"America/Havana"},
		"otp_ttl_seconds": {"300"}, "otp_code_digits": {"6"}, "otp_max_attempts": {"5"},
		"resend_cooldown_seconds": {"60"}, "max_otp_per_recipient_per_day": {"10"},
		"global_daily_sms_limit": {"0"}, "global_daily_budget_cup": {budget},
		"sms_price_saldo": {smsPrice}, "saldo_price_cup": {saldoPrice}, "allow_cross_app_fallback": {"on"},
	}
}

func auditNewNoRedirectClient() *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func auditInsertRequest(t *testing.T, st *store.Store, appID int64, phone, key string) (string, string) {
	t.Helper()
	otpID := otp.NewID("otp")
	jobID := otp.NewID("job")
	now := time.Now().UnixMilli()
	req := &store.OTPRequest{
		ID: otpID, AppID: appID, Phone: phone, Purpose: "login", IdempotencyKey: key,
		RequestHash: "h-" + key, CodeDigits: 6, CodeHash: "hash-" + key,
		MaxAttempts: 5, Status: "pending", ExpiresAt: now + 300_000,
	}
	job := &store.SMSJob{ID: jobID, OTPRequestID: otpID, AppID: appID, Recipient: phone, Status: "queued"}
	if err := st.InsertOTPAndJob(context.Background(), req, job); err != nil {
		t.Fatalf("insert request: %v", err)
	}
	return otpID, jobID
}

func TestAuditMoneyPrecisionRoundTrip(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	code, body, _ := env.postForm("/settings", auditSettingsForm("5.5556", "2", "123.4567"), true)
	if code != 200 {
		t.Fatalf("settings save status=%d body=%s", code, snippet(body))
	}
	st, _ := env.st.GetSettings(ctx)
	if st.SaldoPriceCUP != 5.5556 || st.GlobalDailyBudgetCUP != 123.4567 || st.SMSPriceSaldo != 2 {
		t.Fatalf("settings lost precision: %+v", st)
	}
	_, page := env.get("/settings")
	for _, want := range []string{`name="saldo_price_cup" type="text" inputmode="decimal" value="5.5556"`, `name="global_daily_budget_cup" type="text" inputmode="decimal" value="123.4567"`, `name="sms_price_saldo" type="text" inputmode="decimal" value="2"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("settings page missing %q", want)
		}
	}
	// Saving an unrelated change while keeping the rendered values preserves 5.5556.
	form := auditSettingsForm("5.5556", "2", "123.4567")
	form.Set("resend_cooldown_seconds", "30")
	if code, body, _ := env.postForm("/settings", form, true); code != 200 {
		t.Fatalf("settings resave status=%d body=%s", code, snippet(body))
	}
	st, _ = env.st.GetSettings(ctx)
	if st.SaldoPriceCUP != 5.5556 || st.GlobalDailyBudgetCUP != 123.4567 || st.ResendCooldownSeconds != 30 {
		t.Fatalf("settings resave precision: %+v", st)
	}

	// App budget input keeps 4 decimals.
	app, _, _ := env.st.CreateApp(ctx, "Precision")
	app.DailyBudgetCUP = 11.1112
	if _, err := env.st.UpdateApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	_, appPage := env.get(fmt.Sprintf("/apps/%d", app.ID))
	if !strings.Contains(appPage, `name="daily_budget_cup" type="text" inputmode="decimal" value="11.1112"`) {
		t.Fatal("app budget input lost 4-decimal precision")
	}
	// SIM override inputs keep 4 decimals.
	dev, err := env.st.CreateDevice(ctx, "Redmi")
	if err != nil {
		t.Fatal(err)
	}
	_ = env.st.ApplyTelemetry(ctx, dev.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true}}})
	sims, _ := env.st.ListSimsByDevice(ctx, dev.ID)
	saldo, cup := 1.2345, 6.7891
	if _, err := env.st.UpdateSim(ctx, sims[0].ID, store.SimUpdate{PhoneNumber: "+5355550001", IsActive: true, DailyLimit: 10, SMSCostSaldoOverride: &saldo, SaldoPriceCUPOverride: &cup}); err != nil {
		t.Fatal(err)
	}
	_, devPage := env.get(fmt.Sprintf("/devices/%d", dev.ID))
	if !strings.Contains(devPage, `name="sms_cost_saldo_override" type="text" inputmode="decimal" value="1.2345"`) ||
		!strings.Contains(devPage, `name="saldo_price_cup_override" type="text" inputmode="decimal" value="6.7891"`) {
		t.Fatal("SIM override inputs lost 4-decimal precision")
	}
}

func TestAuditPRGOneTimeSecrets(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	code, createdBody, afterCreateURL := env.postForm("/apps", url.Values{"name": {"PRG App"}}, true)
	if code != http.StatusOK {
		t.Fatalf("create app PRG final status=%d body=%s", code, snippet(createdBody))
	}
	apps, _ := env.st.ListApps(ctx)
	if len(apps) != 1 {
		t.Fatalf("apps=%d want 1", len(apps))
	}
	appID := apps[0].ID
	apiKey := mustMatch(t, `id="api-key-value"[^>]*>([^<]+)<`, createdBody)
	if strings.Contains(afterCreateURL, "reveal=") {
		t.Fatalf("PRG redirect must not put reveal token in URL: %s", afterCreateURL)
	}
	if !strings.HasSuffix(afterCreateURL, fmt.Sprintf("/apps/%d", appID)) {
		t.Fatalf("PRG redirect target = %s", afterCreateURL)
	}
	// Re-GET the clean reveal URL: the HttpOnly one-time cookie was consumed,
	// the key must not reappear and the app must not be created again.
	revealPath := strings.TrimPrefix(afterCreateURL, env.ts.URL)
	_, body2 := env.get(revealPath)
	if strings.Contains(body2, apiKey) {
		t.Fatal("API key was shown again on reload of reveal URL")
	}
	if apps2, _ := env.st.ListApps(ctx); len(apps2) != 1 {
		t.Fatalf("reload duplicated apps: %d", len(apps2))
	}

	// Rotate key: repeat GET of the redirect URL must not rotate again.
	appBefore, _ := env.st.GetApp(ctx, appID)
	rotCode, rotateBody, rotateURL := env.postForm(fmt.Sprintf("/apps/%d/rotate-key", appID), url.Values{}, true)
	if rotCode != http.StatusOK {
		t.Fatalf("rotate key final status=%d", rotCode)
	}
	newKey := mustMatch(t, `id="api-key-value"[^>]*>([^<]+)<`, rotateBody)
	if newKey == apiKey {
		t.Fatal("rotate key returned the same key")
	}
	appAfter, _ := env.st.GetApp(ctx, appID)
	if appAfter.APIKeyHash == appBefore.APIKeyHash {
		t.Fatal("hash did not change after rotation")
	}
	_, body3 := env.get(strings.TrimPrefix(rotateURL, env.ts.URL))
	if strings.Contains(body3, newKey) {
		t.Fatal("rotated key shown again on reload")
	}
	appAfterReload, _ := env.st.GetApp(ctx, appID)
	if appAfterReload.APIKeyHash != appAfter.APIKeyHash {
		t.Fatal("reloading reveal URL rotated the key again")
	}

	// Device create with pairing code: refresh-safe single device/code.
	devCode, devBody, devURL := env.postForm("/devices", url.Values{"name": {"PRG Phone"}}, true)
	if devCode != http.StatusOK {
		t.Fatalf("create device PRG final status=%d", devCode)
	}
	pairCode := mustMatch(t, `id="pair-code-value"[^>]*>([A-Z0-9]{4}-[A-Z0-9]{4})<`, devBody)
	if !strings.Contains(devBody, `id="pairing-live"`) || !strings.Contains(devBody, `data-code-lock="1"`) {
		t.Fatal("device page with fresh pairing code must lock/refresh-wrap the pairing panel")
	}
	devices, _ := env.st.ListDevices(ctx)
	if len(devices) != 1 {
		t.Fatalf("devices=%d want 1", len(devices))
	}
	_, devBody2 := env.get(strings.TrimPrefix(devURL, env.ts.URL))
	if strings.Contains(devBody2, pairCode) {
		t.Fatal("pairing code shown again on reload")
	}
	if devices2, _ := env.st.ListDevices(ctx); len(devices2) != 1 {
		t.Fatalf("reload duplicated devices: %d", len(devices2))
	}
}

func TestAuditHTMXSessionExpiryUsesHXRedirect(t *testing.T) {
	env := newTestEnv(t)
	client := auditNewNoRedirectClient()
	// HTMX partial without session -> 401 + HX-Redirect, not 303 HTML login.
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/partials/overview", nil)
	req.Header.Set("HX-Request", "true")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("HTMX missing session status=%d want 401", resp.StatusCode)
	}
	if loc := resp.Header.Get("HX-Redirect"); loc != "/login" {
		t.Fatalf("HX-Redirect=%q want /login", loc)
	}
	// Non-HTMX request keeps the normal 303 login redirect.
	resp2, err := client.Get(env.ts.URL + "/partials/overview")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusSeeOther || resp2.Header.Get("Location") != "/login" {
		t.Fatalf("non-HTMX status=%d loc=%q", resp2.StatusCode, resp2.Header.Get("Location"))
	}
}

func TestAuditLogsFiltersPagesAndUnknownIDs(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	app, _, _ := env.st.CreateApp(ctx, "KHouse")
	for i := 0; i < 30; i++ {
		auditInsertRequest(t, env.st, app.ID, fmt.Sprintf("+5355559%04d", i), fmt.Sprintf("log-%02d", i))
	}
	// Inverted dates are swapped in both query and rendered inputs, with a notice (not error).
	code, page := env.get("/logs?from=2026-12-31&to=2026-12-01")
	if code != 200 {
		t.Fatalf("logs inverted status=%d", code)
	}
	if !strings.Contains(page, `name="from" type="date" value="2026-12-01"`) || !strings.Contains(page, `name="to" type="date" value="2026-12-31"`) {
		t.Fatal("inverted dates were not reflected back into the filter inputs")
	}
	if !strings.Contains(page, "alert alert-warn") || strings.Contains(page, "No se pudo completar") {
		t.Fatal("inverted dates warning rendered as an error instead of a notice")
	}
	// Out-of-range page clamps to the last page and keeps pagination visible.
	code, page = env.get("/logs?page=99")
	if code != 200 {
		t.Fatalf("logs page=99 status=%d", code)
	}
	if !strings.Contains(page, "página 2 de 2") || strings.Contains(page, "No hay registros con estos filtros") || !strings.Contains(page, "← Anterior") {
		t.Fatalf("page=99 not clamped: %s", snippet(page))
	}
	// Unknown app -> styled 404 (not misleading empty "Todas" page).
	code, page = env.get("/logs?app=99999")
	if code != 404 || !strings.Contains(page, `class="notfound-code">404</span>`) || strings.Contains(page, "0 solicitudes") {
		t.Fatalf("unknown app logs: status=%d body=%s", code, snippet(page))
	}
	// Unknown IDs/requests use the styled 404 too.
	for _, path := range []string{"/logs/otp_does_not_exist", "/devices/99999", "/apps/99999"} {
		code, page = env.get(path)
		if code != 404 || !strings.Contains(page, `class="notfound-code">404</span>`) || strings.Contains(page, "404 page not found") {
			t.Fatalf("%s: status=%d body=%s", path, code, snippet(page))
		}
	}
	// Unknown app metrics and CSV -> 404 (not zeros / "Todas las apps").
	code, page = env.get("/metrics?app=99999")
	if code != 404 || !strings.Contains(page, `class="notfound-code">404</span>`) {
		t.Fatalf("metrics unknown app: status=%d body=%s", code, snippet(page))
	}
	code, page = env.get("/metrics/export.csv?app=99999")
	if code != 404 || strings.Contains(page, "solicitudes") {
		t.Fatalf("metrics csv unknown app: status=%d body=%s", code, snippet(page))
	}
	// Partial refresh includes chrome OOB.
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/partials/overview", nil)
	req.Header.Set("HX-Request", "true")
	resp, _ := env.client.Do(req)
	if resp == nil {
		t.Fatal("htmx overview request failed")
	}
	rawPart, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	partBody := string(rawPart)
	for _, want := range []string{`hx-swap-oob="innerHTML"`, `id="topbar-clock"`, `hx-swap-oob="outerHTML"`, `id="live-pill"`, `id="side-status"`} {
		if !strings.Contains(partBody, want) {
			t.Fatalf("overview partial missing chrome OOB %q", want)
		}
	}
}

func TestAuditDeleteAppConflictCleansToast(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	app, _, _ := env.st.CreateApp(ctx, "Historial")
	auditInsertRequest(t, env.st, app.ID, "+5355550001", "hist-1")
	code, body, _ := env.postForm(fmt.Sprintf("/apps/%d/delete", app.ID), url.Values{}, true)
	if code != 200 {
		t.Fatalf("delete app status=%d body=%s", code, snippet(body))
	}
	if strings.Contains(body, "conflict:") {
		t.Fatal("toast leaks internal conflict: prefix")
	}
	if !strings.Contains(body, "No se puede eliminar la app porque tiene historial de OTP") {
		t.Fatalf("clean conflict message missing: %s", snippet(body))
	}
}

func TestAuditDevicePartialsAndChrome(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	dev, err := env.st.CreateDevice(ctx, "Redmi 15")
	if err != nil {
		t.Fatal(err)
	}
	// Device live + sims partials return chrome OOB and render SIM cards.
	client := env.client
	for _, path := range []string{
		fmt.Sprintf("/partials/devices/%d", dev.ID),
		fmt.Sprintf("/partials/devices/%d/sims", dev.ID),
		fmt.Sprintf("/partials/devices/%d/pairing", dev.ID),
		"/partials/devices",
	} {
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+path, nil)
		req.Header.Set("HX-Request", "true")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		rawPart, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		b := string(rawPart)
		if resp.StatusCode != 200 || !strings.Contains(b, `hx-swap-oob="innerHTML"`) || !strings.Contains(b, `id="topbar-clock"`) {
			t.Fatalf("partial %s missing chrome OOB (status=%d)", path, resp.StatusCode)
		}
	}
	// Device detail page wraps SIM cards in the refreshable guarded partial.
	_, detail := env.get(fmt.Sprintf("/devices/%d", dev.ID))
	if !strings.Contains(detail, `id="sims-live"`) || !strings.Contains(detail, `hx-get="/partials/devices/`+fmt.Sprint(dev.ID)+`/sims"`) || !strings.Contains(detail, `hx-trigger="every 5s"`) {
		t.Fatal("device detail did not wire the guarded SIMs partial")
	}
	if !strings.Contains(detail, `id="pairing-live"`) || !strings.Contains(detail, `hx-get="/partials/devices/`+fmt.Sprint(dev.ID)+`/pairing"`) {
		t.Fatal("device detail did not wire the live pairing partial")
	}
	// The dead #live-dot indicator now exists in the layout.
	if !strings.Contains(detail, `id="live-dot"`) {
		t.Fatal("layout is missing live-dot indicator id")
	}
}

func TestAuditMetricsRateFunnelAndDeviceBreakdown(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	app, _, _ := env.st.CreateApp(ctx, "KHouse")
	dev, err := env.st.CreateDevice(ctx, "Redmi 15")
	if err != nil {
		t.Fatal(err)
	}
	_ = env.st.ApplyTelemetry(ctx, dev.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true}}})
	_, _ = env.st.SetDeviceStatus(ctx, dev.ID, "active")
	sims, _ := env.st.ListSimsByDevice(ctx, dev.ID)
	sim, err := env.st.UpdateSim(ctx, sims[0].ID, store.SimUpdate{PhoneNumber: "+5355550001", IsActive: true, DailyLimit: 10, TitularAppID: &app.ID})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	// Request 1: sent + delivered + verified.
	otp1, job1 := auditInsertRequest(t, env.st, app.ID, "+5355550011", "m-1")
	if _, err := env.st.MarkJobSent(ctx, job1, sim.ID, dev.ID, false, 1, 1, now); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.MarkJobDelivered(ctx, job1, now); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.MarkOTPVerified(ctx, otp1, now); err != nil {
		t.Fatal(err)
	}
	// Request 2: sent, not verified.
	_, job2 := auditInsertRequest(t, env.st, app.ID, "+5355550012", "m-2")
	if _, err := env.st.MarkJobSent(ctx, job2, sim.ID, dev.ID, false, 1, 1, now); err != nil {
		t.Fatal(err)
	}
	// Request 3: failed in dispatch (never sent).
	_, job3 := auditInsertRequest(t, env.st, app.ID, "+5355550013", "m-3")
	if _, err := env.st.MarkJobFailedDispatch(ctx, job3, "no_device", now); err != nil {
		t.Fatal(err)
	}
	m, err := env.st.Metrics(ctx, now-60_000, now+60_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if m.Requests != 3 || m.Sent != 2 || m.Verified != 1 || m.DispatchFailed != 1 || m.VerifyRate() != 0.5 {
		t.Fatalf("metrics semantics: %+v rate=%v", m, m.VerifyRate())
	}
	byDev, err := env.st.MetricsByDevice(ctx, now-60_000, now+60_000, 0)
	if err != nil || len(byDev) != 1 || byDev[0].DeviceName != "Redmi 15" || byDev[0].Sent != 2 {
		t.Fatalf("by device: %+v err=%v", byDev, err)
	}
	loc, _ := time.LoadLocation("America/Havana")
	today := time.UnixMilli(now).In(loc).Format("2006-01-02")
	code, page := env.get("/metrics?from=" + today + "&to=" + today)
	if code != 200 {
		t.Fatalf("metrics page status=%d", code)
	}
	for _, want := range []string{"Fallidos al envío", "50 % de enviados", "Por teléfono", "Redmi 15", "1 fallidas al enviar"} {
		if !strings.Contains(page, want) {
			t.Fatalf("metrics page missing %q", want)
		}
	}
	code, overview := env.get("/")
	if code != 200 || !strings.Contains(overview, "50 % de enviados") {
		t.Fatalf("overview should show verification rate over sent: status=%d", code)
	}
}

func TestAuditOverviewReadySimsExcludesPausedDevice(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	dev, err := env.st.CreateDevice(ctx, "Pausado")
	if err != nil {
		t.Fatal(err)
	}
	_ = env.st.ApplyTelemetry(ctx, dev.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true}}})
	sims, _ := env.st.ListSimsByDevice(ctx, dev.ID)
	if _, err := env.st.UpdateSim(ctx, sims[0].ID, store.SimUpdate{PhoneNumber: "+5355550021", IsActive: true, DailyLimit: 10}); err != nil {
		t.Fatal(err)
	}
	_, _ = env.st.SetDeviceStatus(ctx, dev.ID, "paused")
	// A second SIM is active+configured but absent: neither counts as ready.
	dev2, _ := env.st.CreateDevice(ctx, "Sin SIM")
	_ = env.st.ApplyTelemetry(ctx, dev2.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: false}}})
	sims2, _ := env.st.ListSimsByDevice(ctx, dev2.ID)
	_, _ = env.st.UpdateSim(ctx, sims2[0].ID, store.SimUpdate{PhoneNumber: "+5355550022", IsActive: true, DailyLimit: 10})
	_, _ = env.st.SetDeviceStatus(ctx, dev2.ID, "active")
	_, page := env.get("/")
	if !strings.Contains(page, "0 SIM listas") {
		t.Fatalf("paused/absent SIMs must not count as ready: %s", snippet(page))
	}
}

func TestAuditDeleteLogRecordTerminalOnly(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	app, _, _ := env.st.CreateApp(ctx, "Delete UI")

	// Pending request: detail hides the cleanup action and POST is rejected.
	pendingOTP, _ := auditInsertRequest(t, env.st, app.ID, "+5355550031", "del-pending")
	code, detail := env.get("/logs/" + pendingOTP)
	if code != 200 || strings.Contains(detail, "/delete") {
		t.Fatalf("pending detail must not offer delete: status=%d", code)
	}
	code, body, finalURL := env.postForm("/logs/"+pendingOTP+"/delete", url.Values{}, true)
	if code != 200 || !strings.Contains(finalURL, "err=") || !strings.Contains(body, "No se puede eliminar") {
		t.Fatalf("pending delete should redirect with error: status=%d url=%s body=%s", code, finalURL, snippet(body))
	}
	if _, err := env.st.GetOTPRequest(ctx, pendingOTP); err != nil {
		t.Fatalf("pending request must survive: %v", err)
	}

	// Terminal request: delete form rendered, CSRF enforced, POST removes it.
	terminalOTP, terminalJob := auditInsertRequest(t, env.st, app.ID, "+5355550032", "del-terminal")
	if _, err := env.st.MarkJobFailedDispatch(ctx, terminalJob, "no_device", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	code, detail = env.get("/logs/" + terminalOTP)
	if code != 200 || !strings.Contains(detail, "/logs/"+terminalOTP+"/delete") || !strings.Contains(detail, "Eliminar registro") {
		t.Fatalf("terminal detail missing delete form: status=%d", code)
	}
	if code, _, _ = env.postForm("/logs/"+terminalOTP+"/delete", url.Values{}, false); code != http.StatusForbidden {
		t.Fatalf("delete without CSRF status=%d, want 403", code)
	}
	code, body, finalURL = env.postForm("/logs/"+terminalOTP+"/delete", url.Values{}, true)
	if code != 200 || !strings.Contains(finalURL, "ok=") || !strings.Contains(body, "Registro eliminado") {
		t.Fatalf("terminal delete failed: status=%d url=%s body=%s", code, finalURL, snippet(body))
	}
	if _, err := env.st.GetOTPRequest(ctx, terminalOTP); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted request still present: err=%v", err)
	}
	if _, err := env.st.GetJob(ctx, terminalJob); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted job still present: err=%v", err)
	}
	if code, _ = env.get("/logs/" + terminalOTP); code != http.StatusNotFound {
		t.Fatalf("deleted log detail status=%d, want 404", code)
	}
	// Unknown id POST is a styled 404.
	if code, _, _ = env.postForm("/logs/missing/delete", url.Values{}, true); code != http.StatusNotFound {
		t.Fatalf("missing delete status=%d, want 404", code)
	}
}

func TestAuditTemplatePreviewUsesEffectiveValues(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	app, _, _ := env.st.CreateApp(ctx, "Preview")
	st, _ := env.st.GetSettings(ctx)
	st.OTPCodeDigits = 8
	st.OTPTTLSeconds = 600
	if _, err := env.st.UpdateSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	code, page := env.get(fmt.Sprintf("/apps/%d", app.ID))
	if code != 200 {
		t.Fatalf("app detail status=%d", code)
	}
	if !strings.Contains(page, `data-tpl-digits="8" data-tpl-minutes="10"`) {
		t.Fatal("template preview is not using effective digits/TTL values")
	}
	// Validation enforces effective digits/minutes on save.
	short := strings.Repeat("a", 153) + "{code}{minutes}"
	code, body, _ := env.postForm(fmt.Sprintf("/apps/%d/templates", app.ID), url.Values{"purpose": {"login"}, "name": {"L"}, "body": {short}}, true)
	if code != 200 || !strings.Contains(body, "máximo es 160") {
		t.Fatalf("effective-value template validation failed: status=%d body=%s", code, snippet(body))
	}
	// 153 + 8 + 2 = 163 > 160 rejected; 150 + 8 + 2 = 160 accepted.
	okBody := strings.Repeat("a", 150) + "{code}{minutes}"
	code, body, _ = env.postForm(fmt.Sprintf("/apps/%d/templates", app.ID), url.Values{"purpose": {"login"}, "name": {"L"}, "body": {okBody}}, true)
	if code != 200 || !strings.Contains(body, "Plantilla creada") {
		t.Fatalf("160-char effective template should be accepted: status=%d body=%s", code, snippet(body))
	}
	// Settings change that would make the saved template overflow is rejected.
	st, _ = env.st.GetSettings(ctx)
	st.OTPCodeDigits = 6
	code, body, _ = env.postForm("/settings", url.Values{
		"sending_enabled": {"on"}, "allowed_prefixes": {"+535"}, "timezone": {"America/Havana"},
		"otp_ttl_seconds": {"300"}, "otp_code_digits": {"6"}, "otp_max_attempts": {"5"},
		"resend_cooldown_seconds": {"60"}, "max_otp_per_recipient_per_day": {"10"},
		"global_daily_sms_limit": {"0"}, "global_daily_budget_cup": {"0"},
		"sms_price_saldo": {"1"}, "saldo_price_cup": {"1"}, "allow_cross_app_fallback": {"on"},
	}, true)
	// With 6 digits + 1-minute TTL the template is 150+6+1=157, so this change is allowed.
	if code != 200 || !strings.Contains(body, "Ajustes guardados") {
		t.Fatalf("shorter digits/TTL should be allowed: status=%d body=%s", code, snippet(body))
	}
}
