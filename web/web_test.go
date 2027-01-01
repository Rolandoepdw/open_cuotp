package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/config"
	"github.com/Rolandoepdw/open_cuotp/internal/pool"
	"github.com/Rolandoepdw/open_cuotp/internal/service"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
	"github.com/gorilla/websocket"
)

type testEnv struct {
	t      *testing.T
	st     *store.Store
	pool   *pool.Manager
	ts     *httptest.Server
	client *http.Client
	csrf   string
	pw     string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWithConfig(t, nil)
}

func newTestEnvWithConfig(t *testing.T, mutate func(*config.Config)) *testEnv {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.ResendCooldownSeconds = 0
	settings.MaxOTPPerRecipientPerDay = 100
	if _, err := st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	const pw = "Sup3rSecretPass!"
	if _, err := st.EnsureBootstrapAdmin(ctx, "admin", pw); err != nil {
		t.Fatal(err)
	}
	secret, err := st.Secret(ctx, "otp_secret")
	if err != nil {
		t.Fatal(err)
	}
	pm := pool.NewManager(st)
	pm.SetTimings(500*time.Millisecond, 2*time.Second, 5*time.Second)
	go pm.Run(ctx)
	svc := service.New(st, pm, secret)
	cfg := config.Config{
		Port: "0", Host: "127.0.0.1", DatabasePath: "unused", AdminUsername: "admin", AdminPassword: pw,
		PublicURL: "https://otp.example.test", CookieSecure: false,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := New(cfg, st, svc, pm, secret)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}
	env := &testEnv{t: t, st: st, pool: pm, ts: ts, client: client, pw: pw}
	t.Cleanup(func() {
		ts.Close()
		cancel()
		_ = st.Close()
	})
	env.login()
	return env
}

func (e *testEnv) do(req *http.Request) (*http.Response, string) {
	e.t.Helper()
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("request %s %s: %v", req.Method, req.URL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(body)
}

func (e *testEnv) login() {
	e.t.Helper()
	form := url.Values{"username": {"admin"}, "password": {e.pw}}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, body := e.do(req)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("login status=%d body=%s", resp.StatusCode, snippet(body))
	}
	m := regexp.MustCompile(`name="csrf-token" content="([^"]+)"`).FindStringSubmatch(body)
	if len(m) != 2 {
		e.t.Fatalf("csrf meta not found in %s", snippet(body))
	}
	e.csrf = m[1]
}

func (e *testEnv) get(path string) (int, string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+path, nil)
	resp, body := e.do(req)
	return resp.StatusCode, body
}

func (e *testEnv) postForm(path string, values url.Values, withCSRF bool) (int, string, string) {
	e.t.Helper()
	if withCSRF {
		values.Set("_csrf", e.csrf)
	}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, body := e.do(req)
	return resp.StatusCode, body, resp.Request.URL.String()
}

func snippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 400 {
		return s[:400]
	}
	return s
}

func mustMatch(t *testing.T, re, s string) string {
	t.Helper()
	m := regexp.MustCompile(re).FindStringSubmatch(s)
	if len(m) < 2 {
		t.Fatalf("pattern %q not found in %s", re, snippet(s))
	}
	return m[1]
}

type wsWorker struct {
	t    *testing.T
	conn *websocket.Conn
}

func (w *wsWorker) read(timeout time.Duration) map[string]any {
	w.t.Helper()
	_ = w.conn.SetReadDeadline(time.Now().Add(timeout))
	_, data, err := w.conn.ReadMessage()
	if err != nil {
		w.t.Fatalf("worker read: %v", err)
	}
	var msg map[string]any
	if err := json.Unmarshal(data, &msg); err != nil {
		w.t.Fatalf("worker json: %v", err)
	}
	return msg
}

func (w *wsWorker) send(v any) {
	w.t.Helper()
	if err := w.conn.WriteJSON(v); err != nil {
		w.t.Fatalf("worker write: %v", err)
	}
}

func (e *testEnv) apiSend(key, idem, phone, purpose string) (int, map[string]any) {
	e.t.Helper()
	body := fmt.Sprintf(`{"phone":%q,"purpose":%q,"reference":"extra-42"}`, phone, purpose)
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/v1/otp/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", key)
	req.Header.Set("Idempotency-Key", idem)
	resp, raw := e.do(req)
	var out map[string]any
	_ = json.Unmarshal([]byte(raw), &out)
	return resp.StatusCode, out
}

func TestAdminAndOtpEndToEnd(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Unauthenticated admin page redirects to login.
	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Get(env.ts.URL + "/apps")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("unauth /apps status=%d loc=%s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// CSRF is required for admin mutations.
	code, _, _ := env.postForm("/apps", url.Values{"name": {"SinCSRF"}}, false)
	if code != http.StatusForbidden {
		t.Fatalf("missing csrf status=%d, want 403", code)
	}

	// Create app through the dashboard; key is shown once.
	code, body, _ := env.postForm("/apps", url.Values{"name": {"KHouse"}}, true)
	if code != http.StatusOK {
		t.Fatalf("create app status=%d body=%s", code, snippet(body))
	}
	apiKey := mustMatch(t, `id="api-key-value"[^>]*>([^<]+)<`, body)
	appID := mustMatch(t, `action="/apps/(\d+)/templates"`, body)
	if !strings.HasPrefix(apiKey, "ocp_live_") {
		t.Fatalf("bad api key %q", apiKey)
	}
	// Key is not shown again on reload.
	code, body = env.get("/apps/" + appID)
	if code != 200 || strings.Contains(body, apiKey) {
		t.Fatalf("reload app detail: status=%d leaksKey=%v", code, strings.Contains(body, apiKey))
	}

	// Create template.
	code, body, _ = env.postForm("/apps/"+appID+"/templates", url.Values{
		"purpose": {"login"}, "name": {"Inicio de sesión"}, "body": {"KHouse: tu codigo es {code}. Vence en {minutes} min."},
	}, true)
	if code != 200 || !strings.Contains(body, "Plantilla creada") {
		t.Fatalf("create template status=%d body=%s", code, snippet(body))
	}
	// Invalid template (accent) is rejected with flash error and not saved.
	code, body, _ = env.postForm("/apps/"+appID+"/templates", url.Values{
		"purpose": {"otro"}, "name": {"Malo"}, "body": {"Tu código es {code}"},
	}, true)
	if code != 200 || !strings.Contains(body, "carácter no permitido") {
		t.Fatalf("invalid template should show error: status=%d body=%s", code, snippet(body))
	}

	// Cost settings: 1.5 saldo per SMS × 200 CUP per saldo = 300 CUP per SMS.
	code, body, _ = env.postForm("/settings", url.Values{
		"sending_enabled": {"on"}, "allowed_prefixes": {"+535"}, "timezone": {"America/Havana"},
		"otp_ttl_seconds": {"300"}, "otp_code_digits": {"6"}, "otp_max_attempts": {"5"},
		"resend_cooldown_seconds": {"0"}, "max_otp_per_recipient_per_day": {"10"},
		"global_daily_sms_limit": {"0"}, "global_daily_budget_cup": {"0"},
		"sms_price_saldo": {"1.5"}, "saldo_price_cup": {"200"}, "allow_cross_app_fallback": {"on"},
	}, true)
	if code != 200 || !strings.Contains(body, "Ajustes guardados") || !strings.Contains(body, "300.00 CUP") {
		t.Fatalf("settings update: status=%d body=%s", code, snippet(body))
	}

	// Create device -> pairing code + QR shown once.
	code, body, _ = env.postForm("/devices", url.Values{"name": {"Redmi 15"}}, true)
	if code != http.StatusOK {
		t.Fatalf("create device status=%d body=%s", code, snippet(body))
	}
	pairCode := mustMatch(t, `id="pair-code-value"[^>]*>([A-Z0-9]{4}-[A-Z0-9]{4})<`, body)
	deviceID := mustMatch(t, `hx-get="/partials/devices/(\d+)"`, body)
	if !strings.Contains(body, "data:image/png;base64,") {
		t.Fatal("pairing QR missing")
	}
	// Reload no longer exposes the code.
	code, body = env.get("/devices/" + deviceID)
	if code != 200 || strings.Contains(body, pairCode) {
		t.Fatalf("device reload: status=%d leaksCode=%v", code, strings.Contains(body, pairCode))
	}

	// Pairing with invalid code fails.
	pairBody := `{"code":"AAAA-AAAA","model":"Redmi 15","android_version":"15","app_version":"1.0.0"}`
	resp, err = http.Post(env.ts.URL+"/api/worker/pair", "application/json", strings.NewReader(pairBody))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid pairing status=%d", resp.StatusCode)
	}

	// Pair the device.
	pairReq := fmt.Sprintf(`{"code":%q,"model":"Redmi 15","android_version":"15","app_version":"1.0.0"}`, pairCode)
	resp, err = http.Post(env.ts.URL+"/api/worker/pair", "application/json", strings.NewReader(pairReq))
	if err != nil {
		t.Fatal(err)
	}
	var pairResp map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&pairResp)
	resp.Body.Close()
	if resp.StatusCode != 200 || pairResp["device_token"] == nil || pairResp["ws_url"] != "wss://otp.example.test/ws/worker" {
		t.Fatalf("pair response status=%d body=%v", resp.StatusCode, pairResp)
	}
	token := pairResp["device_token"].(string)

	// Unauthorized WS upgrade is rejected with 401.
	wsBase := "ws" + strings.TrimPrefix(env.ts.URL, "http")
	if _, r, err := websocket.DefaultDialer.Dial(wsBase+"/ws/worker", nil); err == nil || r == nil || r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth ws: err=%v resp=%v", err, r)
	}

	// Authenticated worker connects and reports two SIM slots.
	hdr := http.Header{"Authorization": {"Bearer " + token}}
	conn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws/worker", hdr)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	worker := &wsWorker{t: t, conn: conn}
	t.Cleanup(func() { _ = conn.Close() })
	if msg := worker.read(2 * time.Second); msg["type"] != "welcome" {
		t.Fatalf("welcome=%v", msg)
	}
	worker.send(map[string]any{
		"type": "hello", "app_version": "1.0.0", "android_version": "15", "model": "Redmi 15",
		"battery_level": 88, "is_charging": true,
		"sims": []any{
			map[string]any{"slot": 0, "present": true, "carrier": "CUBACEL", "signal_level": 4},
			map[string]any{"slot": 1, "present": false, "carrier": "", "signal_level": 0},
		},
	})
	if msg := worker.read(2 * time.Second); msg["type"] != "config" {
		t.Fatalf("config=%v", msg)
	}
	sims, err := env.st.ListSimsByDevice(ctx, mustInt64(deviceID))
	if err != nil || len(sims) != 2 {
		t.Fatalf("sims after hello: %v err=%v", sims, err)
	}
	// Configure slot 0 as active, titular of the app.
	code, simBody, simURL := env.postForm(fmt.Sprintf("/sims/%d", sims[0].ID), url.Values{
		"phone_number": {"+53 5555 0101"}, "is_active": {"on"}, "daily_limit": {"20"}, "min_interval_seconds": {"0"},
		"titular_app_id": {appID}, "sms_cost_saldo_override": {""}, "saldo_price_cup_override": {""},
	}, true)
	simsAfter, _ := env.st.ListSimsByDevice(ctx, mustInt64(deviceID))
	if code != 200 || simsAfter[0].PhoneNumber == nil || *simsAfter[0].PhoneNumber != "+5355550101" || !simsAfter[0].IsActive {
		t.Fatalf("update sim failed: code=%d url=%s flash=%s sim=%+v", code, simURL, mustFlash(simBody), simsAfter[0])
	}
	// Second SIM active without titular (pool).
	code, _, _ = env.postForm(fmt.Sprintf("/sims/%d", sims[1].ID), url.Values{
		"phone_number": {"+53 5555 0102"}, "is_active": {"on"}, "daily_limit": {"20"}, "min_interval_seconds": {"0"},
		"titular_app_id": {""}, "sms_cost_saldo_override": {""}, "saldo_price_cup_override": {""},
	}, true)
	if code != 200 {
		t.Fatalf("update sim1 status=%d", code)
	}
	// Make sure sims rows have the updated presence for slot 1 (hello reported absent).
	// Slot 1 is not present, so only slot 0 is eligible; that's what this test uses.

	// Send OTP via public API while the worker answers the handshake.
	type apiResult struct {
		status int
		body   map[string]any
	}
	resCh := make(chan apiResult, 1)
	go func() {
		st, out := env.apiSend(apiKey, "idem-e2e-1", "+5355559999", "login")
		resCh <- apiResult{st, out}
	}()

	offer := worker.read(3 * time.Second)
	if offer["type"] != "job_offer" {
		t.Fatalf("expected job_offer, got %v", offer)
	}
	if offer["phone"] != "+5355559999" || int64(offer["sim_id"].(float64)) != sims[0].ID || int(offer["slot"].(float64)) != 0 {
		t.Fatalf("unexpected offer: %v", offer)
	}
	bodyText := offer["body"].(string)
	codeMatch := regexp.MustCompile(`\d{6}`).FindString(bodyText)
	if codeMatch == "" || !strings.HasPrefix(bodyText, "KHouse: tu codigo es ") {
		t.Fatalf("unexpected SMS body %q", bodyText)
	}
	if !strings.Contains(bodyText, "Vence en 5 min.") {
		t.Fatalf("missing minutes in %q", bodyText)
	}
	jobID := offer["job_id"].(string)
	attemptID := offer["attempt_id"].(string)
	worker.send(map[string]any{"type": "job_accept", "job_id": jobID, "attempt_id": attemptID})
	if commit := worker.read(3 * time.Second); commit["type"] != "job_commit" || commit["attempt_id"] != attemptID {
		t.Fatalf("commit=%v", commit)
	}
	worker.send(map[string]any{"type": "job_started", "job_id": jobID, "attempt_id": attemptID})
	worker.send(map[string]any{"type": "job_sent", "job_id": jobID, "attempt_id": attemptID, "result_code": 0})

	var res apiResult
	select {
	case res = <-resCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for send API response")
	}
	if res.status != http.StatusOK || res.body["status"] != "sent" || res.body["request_id"] == nil {
		t.Fatalf("send response status=%d body=%v", res.status, res.body)
	}
	requestID := res.body["request_id"].(string)
	if exp, _ := res.body["expires_in_seconds"].(float64); exp <= 0 || exp > 300 {
		t.Fatalf("expires_in_seconds=%v", res.body["expires_in_seconds"])
	}
	// Delivery receipt.
	worker.send(map[string]any{"type": "job_delivered", "job_id": jobID, "attempt_id": attemptID, "receipt_code": 0})

	// Cost snapshot in CUP and saldo (1.5 saldo × 200 CUP = 300 CUP).
	job, err := env.st.GetJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "delivered" && job.Status != "sent" {
		t.Fatalf("job status=%s", job.Status)
	}
	// Wait for delivery status asynchronously applied.
	deadline := time.Now().Add(3 * time.Second)
	for job.Status != "delivered" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		job, _ = env.st.GetJob(ctx, jobID)
	}
	if job.Status != "delivered" || job.CostSaldo == nil || *job.CostSaldo != 1.5 || job.CostCUP == nil || *job.CostCUP != 300 || job.IsFallback {
		t.Fatalf("job after delivery: %+v", job)
	}

	// Idempotent replay does not create another offer/SMS.
	st2, out2 := env.apiSend(apiKey, "idem-e2e-1", "+5355559999", "login")
	if st2 != http.StatusOK || out2["status"] != "sent" || out2["request_id"] != requestID {
		t.Fatalf("replay status=%d body=%v", st2, out2)
	}
	// No second job was created for the replay.
	jobs, totalLogs, _ := env.st.ListLogs(ctx, store.LogFilter{Page: 1, PageSize: 10})
	if len(jobs) != 1 || totalLogs != 1 {
		t.Fatalf("expected exactly one log row after replay, got %d / %d", len(jobs), totalLogs)
	}

	// API status polling and verification.
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/v1/otp/requests/"+requestID, nil)
	req.Header.Set("X-API-Key", apiKey)
	resp, raw := env.do(req)
	if resp.StatusCode != 200 || !strings.Contains(raw, `"verified":false`) || !strings.Contains(raw, `"send_status":"delivered"`) {
		t.Fatalf("status poll: %d %s", resp.StatusCode, raw)
	}
	verify := func(code string) (int, map[string]any) {
		b := fmt.Sprintf(`{"request_id":%q,"code":%q}`, requestID, code)
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/v1/otp/verify", strings.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", apiKey)
		r, raw := env.do(req)
		var m map[string]any
		_ = json.Unmarshal([]byte(raw), &m)
		return r.StatusCode, m
	}
	// Wrong code then correct code.
	if st, m := verify("000000"); st != 400 || m["error"] != "invalid_code" || m["attempts_remaining"].(float64) != 4 {
		t.Fatalf("wrong verify: %d %v", st, m)
	}
	if st, m := verify(codeMatch); st != 200 || m["verified"] != true {
		t.Fatalf("verify: %d %v", st, m)
	}
	req, _ = http.NewRequest(http.MethodGet, env.ts.URL+"/v1/otp/requests/"+requestID, nil)
	req.Header.Set("X-API-Key", apiKey)
	resp, raw = env.do(req)
	if resp.StatusCode != 200 || !strings.Contains(raw, `"verified":true`) || !strings.Contains(raw, `"status":"verified"`) {
		t.Fatalf("status after verify: %d %s", resp.StatusCode, raw)
	}

	// Wrong API key rejected.
	req, _ = http.NewRequest(http.MethodGet, env.ts.URL+"/v1/otp/requests/"+requestID, nil)
	req.Header.Set("X-API-Key", "wrong")
	resp, _ = env.do(req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad api key status=%d", resp.StatusCode)
	}

	// Every dashboard page renders with real data.
	pages := []string{"/", "/partials/overview", "/apps", "/apps/" + appID, "/devices", "/partials/devices", "/devices/" + deviceID, "/partials/devices/" + deviceID, "/logs", "/logs/" + requestID, "/metrics", "/settings"}
	for _, p := range pages {
		status, body := env.get(p)
		if status != 200 {
			t.Fatalf("GET %s status=%d body=%s", p, status, snippet(body))
		}
		if strings.Contains(body, "error interno") {
			t.Fatalf("GET %s returned internal error page", p)
		}
	}
	// Key content assertions on rendered pages.
	_, metricsBody := env.get("/metrics")
	for _, want := range []string{"300.00 CUP", "1.50 saldo", "KHouse", "100 %", "Embudo del período"} {
		if !strings.Contains(metricsBody, want) {
			t.Fatalf("metrics page missing %q", want)
		}
	}
	_, logDetail := env.get("/logs/" + requestID)
	for _, want := range []string{"Solicitud OTP", "Intentos de envío", "Intento 1", "300.00 CUP", "Verificado", "Entregado"} {
		if !strings.Contains(logDetail, want) {
			t.Fatalf("log detail missing %q", want)
		}
	}
	_, overview := env.get("/")
	for _, want := range []string{"La centralita está en línea", "Redmi 15", "KHouse", "300.00 CUP"} {
		if !strings.Contains(overview, want) {
			t.Fatalf("overview missing %q", want)
		}
	}
	_, devicePage := env.get("/devices/" + deviceID)
	for _, want := range []string{"Líneas del teléfono", "5355550101", "KHouse", "300.00 CUP"} {
		if !strings.Contains(devicePage, want) {
			t.Fatalf("device page missing %q", want)
		}
	}
	// The 5-second live partial must show today's real usage, not zeros.
	_, livePartial := env.get("/partials/devices/" + deviceID)
	for _, want := range []string{"1 SMS", "300.00 CUP"} {
		if !strings.Contains(livePartial, want) {
			t.Fatalf("device live partial missing %q: %s", want, snippet(livePartial))
		}
	}

	// Metrics CSV export.
	req, _ = http.NewRequest(http.MethodGet, env.ts.URL+"/metrics/export.csv", nil)
	resp, csvBody := env.do(req)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") || !strings.Contains(csvBody, "gasto_cup") || !strings.Contains(csvBody, "TOTAL") || !strings.Contains(csvBody, "300.0000") {
		t.Fatalf("csv export: status=%d ct=%s body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), snippet(csvBody))
	}

	// Pause device: next send must fail with no_device (503), since sims are absent/not online alternative.
	code, _, _ = env.postForm("/devices/"+deviceID+"/pause", url.Values{}, true)
	if code != 200 {
		t.Fatalf("pause status=%d", code)
	}
	st3, out3 := env.apiSend(apiKey, "idem-e2e-2", "+5355559998", "login")
	if st3 != http.StatusServiceUnavailable || out3["error"] != "no_device" {
		t.Fatalf("send while paused: %d %v", st3, out3)
	}
	// Resume and send again to prove the worker still works.
	code, _, _ = env.postForm("/devices/"+deviceID+"/resume", url.Values{}, true)
	if code != 200 {
		t.Fatalf("resume status=%d", code)
	}
	resCh2 := make(chan apiResult, 1)
	go func() {
		st, out := env.apiSend(apiKey, "idem-e2e-3", "+5355559997", "login")
		resCh2 <- apiResult{st, out}
	}()
	offer2 := worker.read(3 * time.Second)
	if offer2["type"] != "job_offer" {
		t.Fatalf("expected offer after resume, got %v", offer2)
	}
	worker.send(map[string]any{"type": "job_accept", "job_id": offer2["job_id"], "attempt_id": offer2["attempt_id"]})
	worker.read(2 * time.Second) // commit
	worker.send(map[string]any{"type": "job_started", "job_id": offer2["job_id"], "attempt_id": offer2["attempt_id"]})
	worker.send(map[string]any{"type": "job_sent", "job_id": offer2["job_id"], "attempt_id": offer2["attempt_id"], "result_code": 0})
	select {
	case r := <-resCh2:
		if r.status != 200 {
			t.Fatalf("send after resume: %d %v", r.status, r.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout after resume")
	}

	// Logout invalidates the session.
	r, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/logout", strings.NewReader(url.Values{"_csrf": {env.csrf}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _ = env.do(r)
	if resp.StatusCode != 200 || !strings.Contains(resp.Request.URL.Path, "/login") {
		t.Fatalf("logout ended at %s status=%d", resp.Request.URL, resp.StatusCode)
	}
	status, _ := env.get("/apps")
	// follow redirect manually without jar? the client jar cookie cleared; expect login page 200 after redirect
	if status != 200 {
		t.Fatalf("post-logout /apps status=%d", status)
	}
}

func TestLoginRateLimitAndPasswordChange(t *testing.T) {
	env := newTestEnv(t)
	// New client without cookies for failure loop.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	for i := 0; i < 8; i++ {
		form := url.Values{"username": {"admin"}, "password": {"wrong-password"}}
		resp, err := c.PostForm(env.ts.URL+"/login", form)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("fail %d status=%d", i, resp.StatusCode)
		}
	}
	resp, err := c.PostForm(env.ts.URL+"/login", url.Values{"username": {"admin"}, "password": {env.pw}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("9th attempt status=%d, want 429", resp.StatusCode)
	}

	// Password change via admin form (uses the logged-in env client).
	code, _, _ := env.postForm("/settings/password", url.Values{
		"current_password": {env.pw}, "new_password": {"NewSecretPass9!"}, "confirm_password": {"NewSecretPass9!"},
	}, true)
	// Redirect to login after update; client follows to login page with flash.
	_ = code
	// Old session must be dead: accessing /apps should land on login, not app list.
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/apps", nil)
	resp2, body := env.do(req)
	if resp2.StatusCode != 200 || !strings.Contains(body, "Entrar al panel") {
		t.Fatalf("old session still valid: status=%d body=%s", resp2.StatusCode, snippet(body))
	}
	// Old password no longer works, new one does (checked at the store boundary,
	// since the login limiter is still counting failures for this test IP).
	if _, err := env.st.AuthenticateAdmin(context.Background(), "admin", env.pw); err == nil {
		t.Fatal("old password still authenticates")
	}
	if _, err := env.st.AuthenticateAdmin(context.Background(), "admin", "NewSecretPass9!"); err != nil {
		t.Fatalf("new password does not authenticate: %v", err)
	}
}

func mustFlash(body string) string {
	re := regexp.MustCompile(`(?s)data-toast.*?<span>(.*?)</span>`)
	m := re.FindStringSubmatch(body)
	if len(m) == 2 {
		return m[1]
	}
	return snippet(body)
}

func TestLoginLimiterReservationIsAtomic(t *testing.T) {
	l := &loginLimiter{attempts: map[string][]time.Time{}}
	var wg sync.WaitGroup
	var okCount atomic.Int32
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.reserve("127.0.0.1") {
				okCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := okCount.Load(); got != loginMaxFails {
		t.Fatalf("concurrent reserves allowed=%d, want %d", got, loginMaxFails)
	}
	l.reset("127.0.0.1")
	if !l.reserve("127.0.0.1") {
		t.Fatal("reset should allow a fresh attempt")
	}
}

func mustInt64(s string) int64 {
	var v int64
	_, _ = fmt.Sscan(s, &v)
	return v
}
