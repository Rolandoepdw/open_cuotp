package config

import "testing"

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PORT", "HOST", "DATABASE_PATH", "ADMIN_USERNAME", "ADMIN_PASSWORD",
		"PUBLIC_URL", "COOKIE_SECURE", "RETENTION_DAYS", "OTP_SECRET", "TRUSTED_PROXY_HOPS",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)
	cfg := Load()
	if cfg.Port != "8080" || cfg.Host != "0.0.0.0" || cfg.DatabasePath != "./data/opencuotp.db" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.AdminUsername != "admin" || cfg.AdminPassword != "" {
		t.Fatalf("unexpected admin defaults: %+v", cfg)
	}
	if cfg.RetentionDays != 90 {
		t.Fatalf("RetentionDays=%d, want default 90", cfg.RetentionDays)
	}
	if cfg.TrustedProxyHops != 0 {
		t.Fatalf("TrustedProxyHops=%d, want default 0", cfg.TrustedProxyHops)
	}
	if !cfg.CookieSecure {
		t.Fatal("CookieSecure must fail closed (true) when no plain-http PUBLIC_URL is configured")
	}
}

func TestLoadCookieSecureAndProxyOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("PUBLIC_URL", "http://localhost:8080")
	t.Setenv("TRUSTED_PROXY_HOPS", "1")
	if Load().CookieSecure {
		t.Fatal("explicit http:// PUBLIC_URL should allow local non-Secure cookies")
	}
	t.Setenv("COOKIE_SECURE", "true")
	if !Load().CookieSecure {
		t.Fatal("explicit COOKIE_SECURE=true must win")
	}
	t.Setenv("PUBLIC_URL", "https://otp.example.test/")
	cfg := Load()
	if cfg.PublicURL != "https://otp.example.test" {
		t.Fatalf("PublicURL=%q, trailing slash not trimmed", cfg.PublicURL)
	}
	if cfg.TrustedProxyHops != 1 {
		t.Fatalf("TrustedProxyHops=%d, want 1", cfg.TrustedProxyHops)
	}
}

func TestRetentionZeroDisablesAndInvalidFallsBack(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("RETENTION_DAYS", "0")
	if got := Load().RetentionDays; got != 0 {
		t.Fatalf("RETENTION_DAYS=0 gave %d, want 0 (disabled)", got)
	}
	t.Setenv("RETENTION_DAYS", "-5")
	if got := Load().RetentionDays; got != 90 {
		t.Fatalf("negative RETENTION_DAYS gave %d, want default 90", got)
	}
	t.Setenv("RETENTION_DAYS", "abc")
	if got := Load().RetentionDays; got != 90 {
		t.Fatalf("invalid RETENTION_DAYS gave %d, want default 90", got)
	}
	t.Setenv("COOKIE_SECURE", "true")
	clear := Load()
	if !clear.CookieSecure {
		t.Fatal("COOKIE_SECURE=true was not honored")
	}
}
