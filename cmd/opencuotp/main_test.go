package main

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rolandoepdw/open_cuotp/internal/config"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func TestResolveOTPSecretExternalDeletesLegacyAndHTTPSFailsClosed(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	legacy, err := st.Secret(ctx, "otp_secret")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{PublicURL: "https://otp.example.test"}
	if _, err := resolveOTPSecret(ctx, st, cfg); err == nil {
		t.Fatal("HTTPS deployment without OTP_SECRET must fail closed")
	}
	external := []byte("01234567890123456789012345678901")
	cfg.OTPSecret = base64.StdEncoding.EncodeToString(external)
	got, err := resolveOTPSecret(ctx, st, cfg)
	if err != nil || string(got) != string(external) {
		t.Fatalf("external secret not used: err=%v", err)
	}
	if string(got) == string(legacy) {
		t.Fatal("external secret must differ from legacy DB secret")
	}
	var n int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM app_secrets WHERE name = 'otp_secret'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("legacy database secret row still present: n=%d err=%v", n, err)
	}
	if _, err := resolveOTPSecret(ctx, st, config.Config{PublicURL: "http://localhost:8080", OTPSecret: "not-base64"}); err == nil || !strings.Contains(err.Error(), "OTP_SECRET") {
		t.Fatalf("invalid OTP_SECRET error = %v", err)
	}
}
