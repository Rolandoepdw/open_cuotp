package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/config"
)

func TestHardeningLoginBodyLimitAndLimiterBeforeParse(t *testing.T) {
	env := newTestEnv(t)
	client := auditNewNoRedirectClient()
	// Oversized Content-Length is rejected before parsing/allocating the body.
	big := strings.Repeat("a", 2<<20)
	req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/login", strings.NewReader("username=admin&password="+big))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("2MB login status=%d, want 413", resp.StatusCode)
	}
	// Chunked body (unknown Content-Length) is capped by MaxBytesReader.
	req, _ = http.NewRequest(http.MethodPost, env.ts.URL+"/login", io.NopCloser(strings.NewReader("username=admin&password="+big)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked oversized login status=%d, want 413", resp.StatusCode)
	}

	// Once the limiter is full, a huge body returns 429 without being parsed.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	for i := 0; i < 8; i++ {
		r, err := c.PostForm(env.ts.URL+"/login", url.Values{"username": {"admin"}, "password": {"wrong-password"}})
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
	}
	req, _ = http.NewRequest(http.MethodPost, env.ts.URL+"/login", strings.NewReader("username=admin&password="+big))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = auditNewNoRedirectClient().Do(req)
	// Note: the new client uses the same RemoteAddr (127.0.0.1) so the limiter applies.
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("locked oversized login status=%d, want 429", resp.StatusCode)
	}
}

func TestHardeningLoginLimiterTrustedProxyAndXSpoofing(t *testing.T) {
	env := newTestEnvWithConfig(t, func(c *config.Config) { c.TrustedProxyHops = 1 })
	post := func(xff, password string) int {
		t.Helper()
		form := url.Values{"username": {"admin"}, "password": {password}}
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", xff)
		resp, err := auditNewNoRedirectClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < 8; i++ {
		if code := post("203.0.113.9", "wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("attacker fail %d status=%d, want 401", i, code)
		}
	}
	if code := post("203.0.113.9", env.pw); code != http.StatusTooManyRequests {
		t.Fatalf("attacker locked status=%d, want 429", code)
	}
	// A different real client behind the same proxy peer must not be blocked.
	if code := post("198.51.100.7", env.pw); code != http.StatusSeeOther {
		t.Fatalf("admin from another client IP status=%d, want 303", code)
	}

	// Without trusted proxy hops, X-Forwarded-For is ignored (anti-spoofing).
	direct := newTestEnvWithConfig(t, nil)
	req, _ := http.NewRequest(http.MethodPost, direct.ts.URL+"/login", strings.NewReader("username=admin&password=wrong-password"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i < 8; i++ {
		req, _ = http.NewRequest(http.MethodPost, direct.ts.URL+"/login", strings.NewReader("username=admin&password=wrong-password"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		resp, err := auditNewNoRedirectClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	req, _ = http.NewRequest(http.MethodPost, direct.ts.URL+"/login", strings.NewReader("username=admin&password="+url.QueryEscape(direct.pw)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", "203.0.113.200")
	resp, err := auditNewNoRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rotated XFF bypassed limiter when proxy trust is off: status=%d", resp.StatusCode)
	}
}

func TestHardeningPasswordChangeIsThrottled(t *testing.T) {
	env := newTestEnv(t)
	for i := 0; i < 8; i++ {
		code, _, _ := env.postForm("/settings/password", url.Values{
			"current_password": {"wrong-password"}, "new_password": {"BrandNewPassphrase9!"}, "confirm_password": {"BrandNewPassphrase9!"},
		}, true)
		if code != 200 {
			t.Fatalf("attempt %d final status=%d", i, code)
		}
	}
	code, body, _ := env.postForm("/settings/password", url.Values{
		"current_password": {env.pw}, "new_password": {"BrandNewPassphrase9!"}, "confirm_password": {"BrandNewPassphrase9!"},
	}, true)
	if code != 200 || !strings.Contains(body, "Demasiados intentos") {
		t.Fatalf("9th password change should be throttled: status=%d hasMsg=%v", code, strings.Contains(body, "Demasiados intentos"))
	}
	if _, err := env.st.AuthenticateAdmin(context.Background(), "admin", env.pw); err != nil {
		t.Fatalf("password must not have changed while throttled: %v", err)
	}
}

func TestHardeningPairingAndAuthRateLimits(t *testing.T) {
	env := newTestEnv(t)
	client := auditNewNoRedirectClient()
	pair := func(body string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/pair", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < pairMaxAttempts; i++ {
		if code := pair(`{"code":"AAAA-AAAA"}`); code != http.StatusBadRequest {
			t.Fatalf("pair attempt %d status=%d, want 400", i, code)
		}
	}
	if code := pair(`{"code":"AAAA-AAAA"}`); code != http.StatusTooManyRequests {
		t.Fatalf("pair over limit status=%d, want 429", code)
	}

	// Invalid API keys are rate limited before the DB lookup keeps running.
	authFailEnv := newTestEnv(t)
	reqWithKey := func(key string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, authFailEnv.ts.URL+"/v1/otp/requests/nope", nil)
		req.Header.Set("X-API-Key", key)
		resp, err := auditNewNoRedirectClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < authFailMax; i++ {
		if code := reqWithKey(fmt.Sprintf("invalid-key-%d", i)); code != http.StatusUnauthorized {
			t.Fatalf("invalid key %d status=%d, want 401", i, code)
		}
	}
	if code := reqWithKey("invalid-key-over"); code != http.StatusTooManyRequests {
		t.Fatalf("auth failures over limit status=%d, want 429", code)
	}
}

func TestHardeningStaticListingFlashSpoofAndHSTS(t *testing.T) {
	env := newTestEnv(t)
	code, body := env.get("/static/")
	if code != http.StatusNotFound || strings.Contains(body, "Directory listing") {
		t.Fatalf("/static/ status=%d, listing must be disabled", code)
	}
	code, _ = env.get("/static/css/app.css")
	if code != http.StatusOK {
		t.Fatalf("/static/css/app.css status=%d, want 200", code)
	}
	_, login := env.get("/login?ok=SPOOFED-MESSAGE")
	if strings.Contains(login, "SPOOFED-MESSAGE") {
		t.Fatal("arbitrary query text must not be rendered as flash")
	}
	_, settings := env.get("/settings?err=SPOOFED-ERROR")
	if strings.Contains(settings, "SPOOFED-ERROR") {
		t.Fatal("arbitrary query error must not be rendered as flash")
	}
	resp, err := env.client.Get(env.ts.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Strict-Transport-Security"); !strings.Contains(got, "max-age=") {
		t.Fatalf("HSTS header missing on https deployment: %q", got)
	}
	// Legitimate PRG flash still works via server-side token.
	code, body, _ = env.postForm("/settings", auditSettingsForm("5.5556", "2", "0"), true)
	if code != 200 || !strings.Contains(body, "Ajustes guardados") {
		t.Fatalf("legit flash missing: status=%d", code)
	}
}

func TestHardeningRevealCookieNotURL(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.postRawNoRedirect("/apps", url.Values{"name": {"Reveal Cookie App"}}, true)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create app status=%d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if strings.Contains(loc, "reveal=") || strings.Contains(loc, "?") {
		t.Fatalf("reveal token leaked in Location: %q", loc)
	}
	var revealCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == revealCookieName {
			revealCookie = c
		}
	}
	if revealCookie == nil || revealCookie.Value == "" || !revealCookie.HttpOnly {
		t.Fatalf("missing HttpOnly reveal cookie: %+v", revealCookie)
	}
	// Consume the cookie by following the clean Location.
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+loc, nil)
	req.AddCookie(revealCookie)
	resp2, page := env.do(req)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("reveal GET status=%d", resp2.StatusCode)
	}
	key := mustMatch(t, `id="api-key-value"[^>]*>([^<]+)<`, page)
	if key == "" {
		t.Fatal("revealed key missing on first GET with cookie")
	}
	// A second GET with the same token (even as query) must not reveal it.
	req, _ = http.NewRequest(http.MethodGet, env.ts.URL+loc+"?reveal="+revealCookie.Value, nil)
	resp3, page2 := env.do(req)
	if resp3.StatusCode != http.StatusOK || strings.Contains(page2, key) {
		t.Fatal("revealed key must be one-time and never accepted from query")
	}
}

const revealCookieName = "ocu_reveal"

func (e *testEnv) postRawNoRedirect(path string, values url.Values, withCSRF bool) (*http.Response, string) {
	e.t.Helper()
	if withCSRF {
		values.Set("_csrf", e.csrf)
	}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{
		Jar: e.client.Jar, Timeout: e.client.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(body)
}
