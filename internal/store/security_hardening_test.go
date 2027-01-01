package store

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

func TestHardeningAdminPasswordPolicy(t *testing.T) {
	ctx := context.Background()
	for _, weak := range []string{"short", "change-me-now", "admin", "password", "qwertyuiop12", "123456789012", "opencuotp1234", strings.Repeat("a", 73)} {
		s, _ := newTestStore(t)
		if _, err := s.EnsureBootstrapAdmin(ctx, "admin", weak); err == nil {
			t.Fatalf("weak bootstrap password %q must be rejected", weak)
		}
	}
	s, _ := newTestStore(t)
	if _, err := s.EnsureBootstrapAdmin(ctx, "admin", "admin"); err == nil {
		t.Fatal("password equal to username must be rejected")
	}
	if created, err := s.EnsureBootstrapAdmin(ctx, "admin", "correct horse battery staple"); err != nil || !created {
		t.Fatalf("strong passphrase rejected: created=%v err=%v", created, err)
	}
	admin, err := s.AuthenticateAdmin(ctx, "admin", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAdminPassword(ctx, admin.ID, "change-me-now"); err == nil {
		t.Fatal("password change to default placeholder must be rejected")
	}
	if err := s.UpdateAdminPassword(ctx, admin.ID, strings.Repeat("x", 73)); err == nil {
		t.Fatal("password change over 72 bytes must be rejected")
	}
	if _, err := s.AuthenticateAdmin(ctx, "admin", strings.Repeat("x", 73)); err == nil {
		t.Fatal("login with over-72-byte password must fail cleanly")
	}
}

func TestHardeningPairingHashRequiresSecretAndExpiredCodeCleared(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	dev, err := s.CreateDevice(ctx, "Redmi")
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("01234567890123456789012345678901")
	other := []byte("fedcba9876543210fedcba9876543210")
	code, _ := otp.GeneratePairingCode()
	hash := otp.HashPairingCodeWithSecret(secret, code)
	exp := now.Add(15 * time.Minute).UnixMilli()
	if err := s.SetPairingCode(ctx, dev.ID, hash, exp); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindDeviceByPairingCodeHash(ctx, otp.HashPairingCodeWithSecret(other, code)); err == nil {
		t.Fatal("pairing hash must not verify with a different secret")
	}
	found, err := s.FindDeviceByPairingCodeHash(ctx, otp.HashPairingCodeWithSecret(secret, code))
	if err != nil || found.ID != dev.ID {
		t.Fatalf("keyed pairing hash did not verify: %+v err=%v", found, err)
	}
	*now = now.Add(16 * time.Minute)
	if err := s.ClearExpiredPairingCodes(ctx, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	var hashVal *string
	if err := s.DB().QueryRowContext(ctx, `SELECT pairing_code_hash FROM devices WHERE id = ?`, dev.ID).Scan(&hashVal); err != nil {
		t.Fatal(err)
	}
	if hashVal != nil {
		t.Fatalf("expired pairing hash still stored: %v", *hashVal)
	}
}

func TestHardeningTerminalRequestsClearCodeHash(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557701", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")
	hashOf := func(id string) string {
		t.Helper()
		var h string
		if err := s.DB().QueryRowContext(ctx, `SELECT code_hash FROM otp_requests WHERE id = ?`, id).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}

	failedOTP, failedJob := auditInsertJob(t, s, app.ID, "+5355557702", "h-failed", now.UnixMilli()+60_000)
	if hashOf(failedOTP) == "" {
		t.Fatal("fixture code_hash missing")
	}
	if _, err := s.MarkJobFailedDispatch(ctx, failedJob, "no_device", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if got := hashOf(failedOTP); got != "" {
		t.Fatalf("failed request kept code_hash %q", got)
	}

	verifiedOTP, _ := auditInsertJob(t, s, app.ID, "+5355557703", "h-verified", now.UnixMilli()+60_000)
	if _, err := s.MarkOTPVerified(ctx, verifiedOTP, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if got := hashOf(verifiedOTP); got != "" {
		t.Fatalf("verified request kept code_hash %q", got)
	}

	expiredOTP, _ := auditInsertJob(t, s, app.ID, "+5355557704", "h-expired", now.UnixMilli()+60_000)
	if err := s.SetOTPStatusAndClear(ctx, expiredOTP, "expired", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if got := hashOf(expiredOTP); got != "" {
		t.Fatalf("expired request kept code_hash %q", got)
	}

	lockedOTP, _ := auditInsertJob(t, s, app.ID, "+5355557705", "h-locked", now.UnixMilli()+60_000)
	for i := 0; i < 5; i++ {
		if _, err := s.RecordFailedOTPAttempt(ctx, lockedOTP, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	req, err := s.GetOTPRequest(ctx, lockedOTP)
	if err != nil || req.Status != "locked" {
		t.Fatalf("request not locked: %+v err=%v", req, err)
	}
	if got := hashOf(lockedOTP); got != "" {
		t.Fatalf("locked request kept code_hash %q", got)
	}

	// An attempt sent before lock (sim) keeps compilable usage of helpers.
	_ = sim
}

func TestHardeningSecureDeleteAndPhysicalPurge(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "secure.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var secureDelete int
	if err := s.DB().QueryRowContext(ctx, `PRAGMA secure_delete`).Scan(&secureDelete); err != nil {
		t.Fatal(err)
	}
	if secureDelete != 1 {
		t.Fatalf("secure_delete=%d, want 1", secureDelete)
	}
	now := time.Now()
	app, _, err := s.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	marker := "PII-MARKER-" + strings.Repeat("Z", 32) + "-END"
	oldOTP, oldJob := auditInsertJob(t, s, app.ID, "+5355557710", "secure-old", now.UnixMilli()+60_000)
	if _, err := s.DB().ExecContext(ctx, `UPDATE otp_requests SET reference = ?, created_at = ?, code_ciphertext = ? WHERE id = ?`,
		marker, now.AddDate(0, 0, -120).UnixMilli(), marker, oldOTP); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkJobFailedDispatch(ctx, oldJob, "no_device", now.AddDate(0, 0, -120).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PurgeOldOTPRequests(ctx, now.AddDate(0, 0, -90).UnixMilli()); err != nil || n != 1 {
		t.Fatalf("purge n=%d err=%v", n, err)
	}
	recentOTP, recentJob := auditInsertJob(t, s, app.ID, "+5355557711", "secure-recent", now.UnixMilli()+60_000)
	if _, err := s.DB().ExecContext(ctx, `UPDATE otp_requests SET reference = ? WHERE id = ?`, marker+"-2", recentOTP); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkJobFailedDispatch(ctx, recentJob, "no_device", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteOTPRequest(ctx, recentOTP); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		raw, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatalf("deleted marker still physically present in %s", filepath.Base(p))
		}
	}
}

func TestHardeningDatabasePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions are not meaningful on Windows")
	}
	dir := filepath.Join(t.TempDir(), "private")
	dbPath := filepath.Join(dir, "opencuotp.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := di.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("db dir mode=%o, want 0700", perm)
	}
	fi, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("db file mode=%o, want 0600", perm)
	}
}

func TestHardeningSecretDelete(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	first, err := s.Secret(ctx, "otp_secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSecret(ctx, "otp_secret"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM app_secrets WHERE name = 'otp_secret'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("secret row after delete=%d err=%v", n, err)
	}
	second, err := s.Secret(ctx, "otp_secret")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("regenerated secret must differ from deleted one")
	}
}
