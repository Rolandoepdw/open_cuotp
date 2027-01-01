// Package config loads runtime configuration from the environment.
package config

import (
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds the process configuration.
type Config struct {
	Port             string
	Host             string
	DatabasePath     string
	AdminUsername    string
	AdminPassword    string
	PublicURL        string
	CookieSecure     bool
	RetentionDays    int
	OTPSecret        string
	TrustedProxyHops int
}

// Load reads .env (if present) without overriding existing environment
// variables, then applies defaults.
func Load() Config {
	_ = godotenv.Load()

	cfg := Config{
		Port:             env("PORT", "8080"),
		Host:             env("HOST", "0.0.0.0"),
		DatabasePath:     env("DATABASE_PATH", "./data/opencuotp.db"),
		AdminUsername:    env("ADMIN_USERNAME", "admin"),
		AdminPassword:    os.Getenv("ADMIN_PASSWORD"),
		PublicURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/"),
		RetentionDays:    intEnv("RETENTION_DAYS", 90),
		OTPSecret:        strings.TrimSpace(os.Getenv("OTP_SECRET")),
		TrustedProxyHops: intEnv("TRUSTED_PROXY_HOPS", 0),
	}
	if raw, ok := os.LookupEnv("COOKIE_SECURE"); ok && raw != "" {
		cfg.CookieSecure = strings.EqualFold(raw, "true") || raw == "1"
	} else {
		// Fail closed: only an explicitly plain-http PUBLIC_URL (local dev)
		// disables Secure cookies; missing configuration keeps Secure=true.
		cfg.CookieSecure = !strings.HasPrefix(strings.ToLower(cfg.PublicURL), "http://")
	}
	return cfg
}

// ListenAddr is the address passed to http.Server.
func (c Config) ListenAddr() string {
	return net.JoinHostPort(c.Host, c.Port)
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func intEnv(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return def
	}
	return v
}

// BoolEnv parses a boolean environment variable, returning def when unset or
// malformed. It is kept for small optional flags used outside Config.
func BoolEnv(key string, def bool) bool {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return def
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return def
	}
	return v
}
