package config

import "testing"

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PORT", "HOST", "DATABASE_PATH", "ADMIN_USERNAME", "ADMIN_PASSWORD",
		"PUBLIC_URL", "COOKIE_SECURE", "RETENTION_DAYS",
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
	if cfg.CookieSecure {
		t.Fatal("CookieSecure should default to false without an https PUBLIC_URL")
	}
}

func TestLoadRetentionAndPublicURLOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("RETENTION_DAYS", "30")
	t.Setenv("PUBLIC_URL", "https://otp.example.test/")
	t.Setenv("ADMIN_PASSWORD", "secret")
	cfg := Load()
	if cfg.RetentionDays != 30 {
		t.Fatalf("RetentionDays=%d, want 30", cfg.RetentionDays)
	}
	if cfg.PublicURL != "https://otp.example.test" {
		t.Fatalf("PublicURL=%q, trailing slash not trimmed", cfg.PublicURL)
	}
	if !cfg.CookieSecure {
		t.Fatal("CookieSecure should follow https PUBLIC_URL when unset")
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
