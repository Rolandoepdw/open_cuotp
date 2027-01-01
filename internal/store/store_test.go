package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

func newTestStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, &now
}

func TestSettingsDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	st, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.OTPTTLSeconds != 300 || st.OTPCodeDigits != 6 || st.OTPMaxAttempts != 5 ||
		st.ResendCooldownSeconds != 60 || st.MaxOTPPerRecipientPerDay != 10 ||
		st.AllowedPrefixes != "+535" || st.Timezone != "America/Havana" ||
		!st.SendingEnabled || !st.AllowCrossAppFallback || st.SMSPriceSaldo != 1 || st.SaldoPriceCUP != 1 {
		t.Fatalf("unexpected defaults: %+v", st)
	}
	st.ResendCooldownSeconds = 30
	st.SMSPriceSaldo = 1.25
	st.SaldoPriceCUP = 200
	st.AllowedPrefixes = "+535, +53"
	st.GlobalDailyBudgetCUP = 500.5
	updated, err := s.UpdateSettings(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ResendCooldownSeconds != 30 || updated.SMSPriceSaldo != 1.25 || updated.SaldoPriceCUP != 200 ||
		updated.AllowedPrefixes != "+535,+53" || updated.GlobalDailyBudgetCUP != 500.5 {
		t.Fatalf("update not persisted: %+v", updated)
	}

	bad := updated
	bad.Timezone = "Not/AZone"
	if _, err := s.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected invalid timezone error")
	}
	bad = updated
	bad.AllowedPrefixes = " , "
	if _, err := s.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected empty prefixes error")
	}
	bad = updated
	bad.SMSPriceSaldo = -1
	if _, err := s.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected negative price error")
	}
	bad = updated
	bad.OTPCodeDigits = 3
	if _, err := s.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected digits error")
	}

	start, end := updated.DayBounds(time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC))
	if time.UnixMilli(start).UTC().Format(time.RFC3339) == "" || end <= start {
		t.Fatal("bad day bounds")
	}
}

func TestAdminBootstrapAndSessions(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	if _, err := s.EnsureBootstrapAdmin(ctx, "admin", "short"); err == nil {
		t.Fatal("short password should fail bootstrap")
	}
	created, err := s.EnsureBootstrapAdmin(ctx, "Admin", "Sup3rSecret!")
	if err != nil || !created {
		t.Fatalf("bootstrap: created=%v err=%v", created, err)
	}
	created, err = s.EnsureBootstrapAdmin(ctx, "other", "AnotherSecret1")
	if err != nil || created {
		t.Fatalf("second bootstrap should be no-op: created=%v err=%v", created, err)
	}
	if _, err := s.AuthenticateAdmin(ctx, "admin", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password err=%v", err)
	}
	admin, err := s.AuthenticateAdmin(ctx, "ADMIN", "Sup3rSecret!")
	if err != nil || admin.Username != "admin" {
		t.Fatalf("auth: %+v err=%v", admin, err)
	}

	token, sess, err := s.CreateSession(ctx, admin.ID, 24*time.Hour)
	if err != nil || token == "" || sess.CSRFToken == "" {
		t.Fatalf("create session: %+v err=%v", sess, err)
	}
	got, err := s.GetSession(ctx, token)
	if err != nil || got.AdminID != admin.ID || got.Username != "admin" || got.CSRFToken != sess.CSRFToken {
		t.Fatalf("get session: %+v err=%v", got, err)
	}
	if err := s.UpdateAdminPassword(ctx, admin.ID, "N3wPassword!"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old session should be revoked, err=%v", err)
	}
	if _, err := s.AuthenticateAdmin(ctx, "admin", "Sup3rSecret!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("old password should fail")
	}
	if _, err := s.AuthenticateAdmin(ctx, "admin", "N3wPassword!"); err != nil {
		t.Fatal(err)
	}

	// Expiry.
	*now = now.Add(48 * time.Hour)
	token2, _, err := s.CreateSession(ctx, admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Hour)
	if _, err := s.GetSession(ctx, token2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session err=%v", err)
	}
}

func TestAppsKeysAndTemplates(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	app, key, err := s.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	if key == "" || app.APIKeyHint == "" || app.APIKeyHash == "" || !app.IsActive {
		t.Fatalf("bad app: %+v", app)
	}
	byKey, err := s.GetAppByKeyHash(ctx, otp.HashToken(key))
	if err != nil || byKey.ID != app.ID {
		t.Fatalf("lookup by key: %+v err=%v", byKey, err)
	}
	if _, err := s.GetAppByKeyHash(ctx, otp.HashToken("nope")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key err=%v", err)
	}

	rotated, newKey, err := s.RotateAppKey(ctx, app.ID)
	if err != nil || newKey == key || rotated.APIKeyHash == app.APIKeyHash {
		t.Fatalf("rotate failed: %+v err=%v", rotated, err)
	}
	if _, err := s.GetAppByKeyHash(ctx, otp.HashToken(key)); !errors.Is(err, ErrNotFound) {
		t.Fatal("old key should stop working")
	}

	ttl := 120
	attempts := 3
	app.OTPTTLSeconds = &ttl
	app.OTPMaxAttempts = &attempts
	app.DailySMSLimit = 50
	app.DailyBudgetCUP = 250.25
	app.IsActive = false
	updated, err := s.UpdateApp(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	if updated.OTPTTLSeconds == nil || *updated.OTPTTLSeconds != 120 || updated.OTPMaxAttempts == nil ||
		*updated.OTPMaxAttempts != 3 || updated.DailySMSLimit != 50 || updated.DailyBudgetCUP != 250.25 || updated.IsActive {
		t.Fatalf("app update not persisted: %+v", updated)
	}
	bad := updated
	bad.OTPTTLSeconds = &ttl
	*bad.OTPTTLSeconds = 5
	if _, err := s.UpdateApp(ctx, bad); err == nil {
		t.Fatal("expected invalid app TTL error")
	}

	tpl, err := s.CreateTemplate(ctx, app.ID, "login", "Login", "KHouse: tu codigo es {code}. Vence en {minutes} min.")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTemplateByPurpose(ctx, app.ID, "login")
	if err != nil || got.ID != tpl.ID {
		t.Fatalf("get by purpose: %+v err=%v", got, err)
	}
	if _, err := s.CreateTemplate(ctx, app.ID, "login", "Dup", "Codigo {code}"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate purpose err=%v", err)
	}
	if _, err := s.CreateTemplate(ctx, app.ID, "otro", "Mal", "Tu código es {code}"); err == nil {
		t.Fatal("accent should be rejected")
	}
	if _, err := s.CreateTemplate(ctx, app.ID, "otro", "Mal", "Sin marcador"); err == nil {
		t.Fatal("missing {code} should be rejected")
	}
	upd, err := s.UpdateTemplate(ctx, tpl.ID, "registro", "Registro", "KHouse: registra tu cuenta con {code}")
	if err != nil || upd.Purpose != "registro" || upd.Name != "Registro" {
		t.Fatalf("update template: %+v err=%v", upd, err)
	}
	if err := s.DeleteTemplate(ctx, tpl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTemplate(ctx, tpl.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted template err=%v", err)
	}
	if err := s.DeleteApp(ctx, app.ID); err != nil {
		t.Fatalf("delete app: %v", err)
	}
}

func TestDevicePairingTelemetryAndSims(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, err := s.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	dev, err := s.CreateDevice(ctx, "Redmi 15")
	if err != nil || dev.Status != "pending" || dev.HasToken {
		t.Fatalf("create device: %+v err=%v", dev, err)
	}
	secret := []byte("01234567890123456789012345678901")
	formatted, _ := otp.GeneratePairingCode()
	codeHash := otp.HashPairingCodeWithSecret(secret, formatted)
	if err := s.SetPairingCode(ctx, dev.ID, codeHash, now.Add(15*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	found, err := s.FindDeviceByPairingCodeHash(ctx, otp.HashPairingCodeWithSecret(secret, " "+formatted+" "))
	if err != nil || found.ID != dev.ID {
		t.Fatalf("find by pairing code: %+v err=%v", found, err)
	}
	if _, err := s.FindDeviceByPairingCodeHash(ctx, otp.HashPairingCodeWithSecret(secret, "AAAA-AAAA")); !errors.Is(err, ErrNotFound) {
		t.Fatal("unknown pairing code should not resolve")
	}
	*now = now.Add(16 * time.Minute)
	if _, err := s.FindDeviceByPairingCodeHash(ctx, otp.HashPairingCodeWithSecret(secret, formatted)); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired pairing code should not resolve")
	}
	*now = now.Add(-16 * time.Minute)
	token, tokenHash := otp.GenerateDeviceToken()
	paired, err := s.CompletePairing(ctx, codeHash, tokenHash, "Redmi 15", "15", "1.0.0")
	if err != nil || paired.Status != "active" || !paired.HasToken || paired.PairingExpiresAt != nil || paired.ID != dev.ID {
		t.Fatalf("complete pairing: %+v err=%v", paired, err)
	}
	// The pairing code is single-use even under a replay with a fresh token.
	_, tokenHash2 := otp.GenerateDeviceToken()
	if _, err := s.CompletePairing(ctx, codeHash, tokenHash2, "Redmi 15", "15", "1.0.0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reused pairing code err=%v, want ErrNotFound", err)
	}
	byToken, err := s.DeviceByTokenHash(ctx, otp.HashToken(token))
	if err != nil || byToken.ID != dev.ID {
		t.Fatalf("device by token: %+v err=%v", byToken, err)
	}
	if _, err := s.FindDeviceByPairingCodeHash(ctx, codeHash); !errors.Is(err, ErrNotFound) {
		t.Fatal("pairing code must be single-use")
	}

	// Telemetry creates both slots, active only after admin config.
	battery := 87
	charging := true
	tel := Telemetry{
		BatteryLevel: &battery, IsCharging: &charging, Model: "Redmi 15", AndroidVersion: "15", AppVersion: "1.0.0",
		Sims: []SimReport{
			{Slot: 0, Present: true, Carrier: "CUBACEL", SignalLevel: 3},
			{Slot: 1, Present: false, Carrier: "", SignalLevel: 0},
		},
	}
	if err := s.ApplyTelemetry(ctx, dev.ID, tel); err != nil {
		t.Fatal(err)
	}
	dev, _ = s.GetDevice(ctx, dev.ID)
	if dev.LastSeenAt == nil || dev.BatteryLevel == nil || *dev.BatteryLevel != 87 || dev.IsCharging == nil || !*dev.IsCharging {
		t.Fatalf("telemetry not applied: %+v", dev)
	}
	sims, err := s.ListSimsByDevice(ctx, dev.ID)
	if err != nil || len(sims) != 2 {
		t.Fatalf("sims: %+v err=%v", sims, err)
	}
	sim0, sim1 := sims[0], sims[1]
	if sim0.Slot != 0 || !sim0.IsPresent || sim0.IsActive || sim0.PhoneNumber != nil || sim0.DailyLimit != 30 {
		t.Fatalf("unexpected sim0: %+v", sim0)
	}
	if sim1.Slot != 1 || sim1.IsPresent {
		t.Fatalf("unexpected sim1: %+v", sim1)
	}

	// Activation requires a number.
	if _, err := s.UpdateSim(ctx, sim0.ID, SimUpdate{IsActive: true, DailyLimit: 20, MinIntervalSeconds: 2}); err == nil {
		t.Fatal("expected error activating SIM without phone")
	}
	costOverride := 1.5
	saldoOverride := 180.0
	upd, err := s.UpdateSim(ctx, sim0.ID, SimUpdate{
		PhoneNumber: "+53 5555 1234", IsActive: true, DailyLimit: 20, MinIntervalSeconds: 5,
		SMSCostSaldoOverride: &costOverride, SaldoPriceCUPOverride: &saldoOverride, TitularAppID: &app.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if upd.PhoneNumber == nil || *upd.PhoneNumber != "+5355551234" || !upd.IsActive || upd.TitularAppID == nil || *upd.TitularAppID != app.ID {
		t.Fatalf("sim update not persisted: %+v", upd)
	}
	if upd.SMSCostSaldoOverride == nil || *upd.SMSCostSaldoOverride != 1.5 || upd.SaldoPriceCUPOverride == nil || *upd.SaldoPriceCUPOverride != 180 {
		t.Fatalf("cost overrides not persisted: %+v", upd)
	}

	// Assigning the same app to another SIM transfers titular automatically.
	dev2, err := s.CreateDevice(ctx, "Redmi 8")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyTelemetry(ctx, dev2.ID, Telemetry{Sims: []SimReport{{Slot: 0, Present: true, Carrier: "CUBACEL", SignalLevel: 2}}}); err != nil {
		t.Fatal(err)
	}
	sims2, _ := s.ListSimsByDevice(ctx, dev2.ID)
	other, err := s.UpdateSim(ctx, sims2[0].ID, SimUpdate{
		PhoneNumber: "+5355555678", IsActive: true, DailyLimit: 15, MinIntervalSeconds: 1, TitularAppID: &app.ID,
	})
	if err != nil || other.TitularAppID == nil || *other.TitularAppID != app.ID {
		t.Fatalf("second sim titular: %+v err=%v", other, err)
	}
	old, _ := s.GetSim(ctx, sim0.ID)
	if old.TitularAppID != nil {
		t.Fatalf("previous titular should be cleared: %+v", old)
	}

	// Duplicate phone number conflict.
	dev3, _ := s.CreateDevice(ctx, "Duplicado")
	if err := s.ApplyTelemetry(ctx, dev3.ID, Telemetry{Sims: []SimReport{{Slot: 0, Present: true}}}); err != nil {
		t.Fatal(err)
	}
	sims3, _ := s.ListSimsByDevice(ctx, dev3.ID)
	if _, err := s.UpdateSim(ctx, sims3[0].ID, SimUpdate{PhoneNumber: "+5355555678", DailyLimit: 10, MinIntervalSeconds: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate phone err=%v", err)
	}

	// Revoke clears the token.
	revoked, err := s.RevokeDevice(ctx, dev.ID)
	if err != nil || revoked.Status != "revoked" || revoked.HasToken {
		t.Fatalf("revoke: %+v err=%v", revoked, err)
	}
	if _, err := s.DeviceByTokenHash(ctx, otp.HashToken(token)); !errors.Is(err, ErrNotFound) {
		t.Fatal("revoked token should not resolve")
	}
}

func TestOTPJobLifecycleAndLimits(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, err := s.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := s.CreateDevice(ctx, "Redmi 15")
	if err := s.ApplyTelemetry(ctx, dev.ID, Telemetry{Sims: []SimReport{{Slot: 0, Present: true, Carrier: "CUBACEL"}}}); err != nil {
		t.Fatal(err)
	}
	sims, _ := s.ListSimsByDevice(ctx, dev.ID)
	sim, err := s.UpdateSim(ctx, sims[0].ID, SimUpdate{PhoneNumber: "+5355550001", IsActive: true, DailyLimit: 5, MinIntervalSeconds: 0, TitularAppID: &app.ID})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := s.CreateTemplate(ctx, app.ID, "login", "Login", "KHouse: tu codigo es {code}. Vence en {minutes} min.")
	if err != nil {
		t.Fatal(err)
	}

	nowMs := now.UnixMilli()
	otpID := otp.NewID("otp")
	jobID := otp.NewID("job")
	cipher, err := otp.SealCode([]byte("secret"), otpID, "123456")
	if err != nil {
		t.Fatal(err)
	}
	req := &OTPRequest{
		ID: otpID, AppID: app.ID, Phone: "+5355550001", Purpose: "login", TemplateID: &tpl.ID,
		Reference: "user-7", IdempotencyKey: "idem-1", RequestHash: "hash-1", CodeDigits: 6,
		CodeHash: otp.HashCode([]byte("secret"), otpID, "123456"), CodeCiphertext: &cipher,
		MaxAttempts: 3, Status: "pending", ExpiresAt: nowMs + 300_000,
	}
	job := &SMSJob{ID: jobID, OTPRequestID: otpID, AppID: app.ID, Recipient: "+5355550001"}
	if err := s.InsertOTPAndJob(ctx, req, job); err != nil {
		t.Fatal(err)
	}
	gotReq, err := s.GetOTPRequest(ctx, otpID)
	if err != nil || gotReq.Phone != "+5355550001" || gotReq.TemplateID == nil || *gotReq.TemplateID != tpl.ID {
		t.Fatalf("get OTP: %+v err=%v", gotReq, err)
	}
	if gotReq.CodeCiphertext == nil || *gotReq.CodeCiphertext != cipher {
		t.Fatal("ciphertext not stored")
	}
	gotByKey, gotJob, err := s.GetOTPByIdempotencyKey(ctx, app.ID, "idem-1")
	if err != nil || gotByKey.ID != otpID || gotJob.ID != jobID || gotJob.Status != "queued" {
		t.Fatalf("idempotency lookup: %+v %+v err=%v", gotByKey, gotJob, err)
	}

	// Attempts 1 and 2 are numbered sequentially.
	a1 := &SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, a1); err != nil || a1.AttemptNo != 1 || a1.ID == "" {
		t.Fatalf("attempt1: %+v err=%v", a1, err)
	}
	a2 := &SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, a2); err != nil || a2.AttemptNo != 2 {
		t.Fatalf("attempt2: %+v err=%v", a2, err)
	}
	if ok, _ := s.MarkAttemptAccepted(ctx, a1.ID, nowMs); !ok {
		t.Fatal("accept failed")
	}
	if ok, _ := s.MarkAttemptCommitted(ctx, a1.ID, nowMs); !ok {
		t.Fatal("commit failed")
	}
	if ok, _ := s.MarkAttemptStarted(ctx, a1.ID, nowMs); !ok {
		t.Fatal("start failed")
	}
	if ok, _ := s.MarkAttemptSent(ctx, a1.ID, 0, nowMs); !ok {
		t.Fatal("attempt sent failed")
	}
	if ok, _ := s.MarkAttemptSent(ctx, a1.ID, 0, nowMs); ok {
		t.Fatal("second mark sent should be idempotent false")
	}
	if ok, _ := s.MarkAttemptFailed(ctx, a2.ID, "accept_timeout", nowMs); !ok {
		t.Fatal("attempt fail failed")
	}

	changed, err := s.MarkJobSent(ctx, jobID, sim.ID, dev.ID, false, 1.0, 200.0, nowMs)
	if err != nil || !changed {
		t.Fatalf("mark job sent: changed=%v err=%v", changed, err)
	}
	changed, err = s.MarkJobSent(ctx, jobID, sim.ID, dev.ID, false, 1.0, 200.0, nowMs)
	if err != nil || changed {
		t.Fatalf("duplicate mark job sent should be no-op: changed=%v err=%v", changed, err)
	}
	gotJob, _ = s.GetJob(ctx, jobID)
	if gotJob.Status != "sent" || gotJob.SimID == nil || *gotJob.SimID != sim.ID || gotJob.CostCUP == nil || *gotJob.CostCUP != 200 ||
		gotJob.SentAt == nil || gotJob.IsFallback {
		t.Fatalf("job after sent: %+v", gotJob)
	}
	gotReq, _ = s.GetOTPRequest(ctx, otpID)
	if gotReq.CodeCiphertext != nil {
		t.Fatal("ciphertext must be cleared after send")
	}
	if ok, _ := s.MarkJobDelivered(ctx, jobID, nowMs+1000); !ok {
		t.Fatal("mark delivered failed")
	}
	if ok, _ := s.MarkJobDelivered(ctx, jobID, nowMs+1000); ok {
		t.Fatal("duplicate delivered should be no-op")
	}
	gotJob, _ = s.GetJob(ctx, jobID)
	if gotJob.Status != "delivered" || gotJob.DeliveredAt == nil {
		t.Fatalf("job after delivered: %+v", gotJob)
	}

	// Limits and aggregates.
	if last, _ := s.LastOTPRequestTime(ctx, "+5355550001"); last != nowMs {
		t.Fatalf("last request time = %d, want %d", last, nowMs)
	}
	if n, _ := s.CountOTPRequestsByPhoneInRange(ctx, "+5355550001", nowMs-1, nowMs+1); n != 1 {
		t.Fatalf("count by phone = %d", n)
	}
	if n, _ := s.CountSentJobsInRange(ctx, app.ID, nowMs-1, nowMs+1); n != 1 {
		t.Fatalf("count sent app = %d", n)
	}
	if n, _ := s.CountSentJobsInRange(ctx, 0, nowMs-1, nowMs+1); n != 1 {
		t.Fatalf("count sent global = %d", n)
	}
	if sum, _ := s.SumSentCostInRange(ctx, app.ID, nowMs-1, nowMs+1); sum != 200 {
		t.Fatalf("cost sum = %v", sum)
	}
	usage, err := s.SimUsageForRange(ctx, nowMs-1, nowMs+1)
	if err != nil || usage[sim.ID].Sent != 1 || usage[sim.ID].CostCUP != 200 {
		t.Fatalf("sim usage: %+v err=%v", usage, err)
	}

	// Failed attempts lock the OTP and wipe ciphertext.
	verifyReqID := otp.NewID("otp")
	verifyCipher, _ := otp.SealCode([]byte("secret"), verifyReqID, "654321")
	vreq := &OTPRequest{
		ID: verifyReqID, AppID: app.ID, Phone: "+5355550002", Purpose: "login", TemplateID: &tpl.ID,
		IdempotencyKey: "idem-2", RequestHash: "hash-2", CodeDigits: 6,
		CodeHash: otp.HashCode([]byte("secret"), verifyReqID, "654321"), CodeCiphertext: &verifyCipher,
		MaxAttempts: 2, Status: "pending", ExpiresAt: nowMs + 300_000,
	}
	vjob := &SMSJob{ID: otp.NewID("job"), OTPRequestID: verifyReqID, AppID: app.ID, Recipient: "+5355550002"}
	if err := s.InsertOTPAndJob(ctx, vreq, vjob); err != nil {
		t.Fatal(err)
	}
	r1, err := s.RecordFailedOTPAttempt(ctx, verifyReqID, nowMs)
	if err != nil || r1.Attempts != 1 || r1.Status != "pending" {
		t.Fatalf("attempt1 fail: %+v err=%v", r1, err)
	}
	r2, err := s.RecordFailedOTPAttempt(ctx, verifyReqID, nowMs)
	if err != nil || r2.Attempts != 2 || r2.Status != "locked" || r2.CodeCiphertext != nil {
		t.Fatalf("attempt2 fail: %+v err=%v", r2, err)
	}

	// Expiry: queued job + pending OTP become failed; delivered OTP becomes expired.
	expID := otp.NewID("otp")
	expReq := &OTPRequest{
		ID: expID, AppID: app.ID, Phone: "+5355550003", Purpose: "login", TemplateID: &tpl.ID,
		IdempotencyKey: "idem-3", RequestHash: "hash-3", CodeDigits: 6,
		CodeHash: "h", MaxAttempts: 5, Status: "pending", ExpiresAt: nowMs + 60_000,
	}
	expJob := &SMSJob{ID: otp.NewID("job"), OTPRequestID: expID, AppID: app.ID, Recipient: "+5355550003"}
	if err := s.InsertOTPAndJob(ctx, expReq, expJob); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(6 * time.Minute)
	if err := s.ExpireStale(ctx, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	expReqAfter, _ := s.GetOTPRequest(ctx, expID)
	expJobAfter, _ := s.GetJob(ctx, expJob.ID)
	if expReqAfter.Status != "expired" || expJobAfter.Status != "failed" || expJobAfter.FailureCode == nil || *expJobAfter.FailureCode != "expired" {
		t.Fatalf("expiry: req=%+v job=%+v", expReqAfter, expJobAfter)
	}
	firstAfter, _ := s.GetOTPRequest(ctx, otpID)
	if firstAfter.Status != "expired" {
		t.Fatalf("pending sent OTP should expire, got %s", firstAfter.Status)
	}

	// Dispatch failure marks OTP failed.
	failID := otp.NewID("otp")
	failJobID := otp.NewID("job")
	freq := &OTPRequest{
		ID: failID, AppID: app.ID, Phone: "+5355550004", Purpose: "login", TemplateID: &tpl.ID,
		IdempotencyKey: "idem-4", RequestHash: "hash-4", CodeDigits: 6,
		CodeHash: "h", MaxAttempts: 5, Status: "pending", ExpiresAt: now.UnixMilli() + 300_000,
	}
	fjob := &SMSJob{ID: failJobID, OTPRequestID: failID, AppID: app.ID, Recipient: "+5355550004"}
	if err := s.InsertOTPAndJob(ctx, freq, fjob); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkJobFailedDispatch(ctx, failJobID, "no_device", now.UnixMilli()); err != nil || !ok {
		t.Fatalf("fail dispatch: ok=%v err=%v", ok, err)
	}
	freqAfter, _ := s.GetOTPRequest(ctx, failID)
	fjobAfter, _ := s.GetJob(ctx, failJobID)
	if freqAfter.Status != "failed" || fjobAfter.Status != "failed" || *fjobAfter.FailureStage != "dispatch" {
		t.Fatalf("dispatch failure state: req=%+v job=%+v", freqAfter, fjobAfter)
	}

	// Delivered failure keeps sent_at and cost.
	dfReqID := otp.NewID("otp")
	dfJobID := otp.NewID("job")
	dfReq := &OTPRequest{
		ID: dfReqID, AppID: app.ID, Phone: "+5355550005", Purpose: "login", TemplateID: &tpl.ID,
		IdempotencyKey: "idem-5", RequestHash: "hash-5", CodeDigits: 6,
		CodeHash: "h", MaxAttempts: 5, Status: "pending", ExpiresAt: now.UnixMilli() + 300_000,
	}
	dfJob := &SMSJob{ID: dfJobID, OTPRequestID: dfReqID, AppID: app.ID, Recipient: "+5355550005"}
	if err := s.InsertOTPAndJob(ctx, dfReq, dfJob); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkJobSent(ctx, dfJobID, sim.ID, dev.ID, false, 1.0, 200.0, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("send for delivery-failure test: ok=%v err=%v", ok, err)
	}
	if ok, err := s.MarkJobDeliveryFailed(ctx, dfJobID, "delivery_failed_64", now.UnixMilli()+5000); err != nil || !ok {
		t.Fatalf("delivery failed: ok=%v err=%v", ok, err)
	}
	dfJobAfter, _ := s.GetJob(ctx, dfJobID)
	if dfJobAfter.Status != "failed" || dfJobAfter.FailureStage == nil || *dfJobAfter.FailureStage != "delivery" || dfJobAfter.SentAt == nil || dfJobAfter.CostCUP == nil {
		t.Fatalf("job after delivery failure: %+v", dfJobAfter)
	}
	// A delivered job cannot later become a delivery failure.
	if ok, _ := s.MarkJobDeliveryFailed(ctx, jobID, "x", now.UnixMilli()); ok {
		t.Fatal("delivered job must not transition to failed")
	}
	_ = gotJob
}
