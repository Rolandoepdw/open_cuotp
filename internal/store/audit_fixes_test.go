package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

func auditInsertJob(t *testing.T, s *Store, appID int64, phone, key string, expiresAt int64) (string, string) {
	t.Helper()
	otpID := otp.NewID("otp")
	jobID := otp.NewID("job")
	req := &OTPRequest{
		ID: otpID, AppID: appID, Phone: phone, Purpose: "login", IdempotencyKey: key,
		RequestHash: "h-" + key, CodeDigits: 6, CodeHash: "hash-" + key,
		MaxAttempts: 5, Status: "pending", ExpiresAt: expiresAt,
	}
	job := &SMSJob{ID: jobID, OTPRequestID: otpID, AppID: appID, Recipient: phone, Status: "queued"}
	if err := s.InsertOTPAndJob(context.Background(), req, job); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	return otpID, jobID
}

func auditAddSim(t *testing.T, s *Store, name, phone string, active, present bool, titular *int64) (Device, Sim) {
	t.Helper()
	ctx := context.Background()
	dev, err := s.CreateDevice(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyTelemetry(ctx, dev.ID, Telemetry{Sims: []SimReport{{Slot: 0, Present: present}}}); err != nil {
		t.Fatal(err)
	}
	sims, err := s.ListSimsByDevice(ctx, dev.ID)
	if err != nil || len(sims) == 0 {
		t.Fatalf("sims: %+v err=%v", sims, err)
	}
	sim, err := s.UpdateSim(ctx, sims[0].ID, SimUpdate{PhoneNumber: phone, IsActive: active, DailyLimit: 10, MinIntervalSeconds: 0, TitularAppID: titular})
	if err != nil {
		t.Fatal(err)
	}
	return dev, sim
}

func TestAuditDayBoundsAndCalendarDays(t *testing.T) {
	loc, err := time.LoadLocation("America/Havana")
	if err != nil {
		t.Fatal(err)
	}
	// Use historical dates with stable rules: future Cuba DST policy changed
	// (permanent summer time), so fixed future dates are tzdata-dependent.
	// 2024-03-10 starts at 01:00 local because 00:00 does not exist.
	mar9Start, mar9End := DayBoundsForDate(2024, 3, 9, loc)
	mar10Start, mar10End := DayBoundsForDate(2024, 3, 10, loc)
	if mar9End != mar10Start {
		t.Fatalf("DST spring gap: day 9 end=%d != day 10 start=%d", mar9End, mar10Start)
	}
	if hours := time.Duration(mar9End-mar9Start) * time.Millisecond; hours != 24*time.Hour {
		t.Fatalf("Mar 9 should be 24h, got %v", hours)
	}
	if hours := time.Duration(mar10End-mar10Start) * time.Millisecond; hours != 23*time.Hour {
		t.Fatalf("Mar 10 should be 23h, got %v", hours)
	}
	startLocal := time.UnixMilli(mar10Start).In(loc)
	if startLocal.Day() != 10 || startLocal.Hour() != 1 {
		t.Fatalf("Mar 10 first instant = %v, want 01:00 local", startLocal)
	}
	// Fall back 2024-11-03 is 25h.
	nov3Start, nov3End := DayBoundsForDate(2024, 11, 3, loc)
	if hours := time.Duration(nov3End-nov3Start) * time.Millisecond; hours != 25*time.Hour {
		t.Fatalf("Nov 3 should be 25h, got %v", hours)
	}
	if got := CalendarDaysInclusive(time.Date(2026, 3, 1, 0, 0, 0, 0, loc), time.Date(2026, 6, 1, 0, 0, 0, 0, loc)); got != 93 {
		t.Fatalf("calendar days Mar1..Jun1 = %d, want 93", got)
	}
	if got := CalendarDaysInclusive(time.Date(2026, 3, 8, 0, 0, 0, 0, loc), time.Date(2026, 3, 8, 0, 0, 0, 0, loc)); got != 1 {
		t.Fatalf("single DST day = %d, want 1", got)
	}
}

func TestAuditSettingsTTLAndTimezoneValidation(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	st, _ := s.GetSettings(ctx)
	st.Timezone = "   "
	if _, err := s.UpdateSettings(ctx, st); err == nil {
		t.Fatal("empty timezone must be rejected")
	}
	st, _ = s.GetSettings(ctx)
	st.OTPTTLSeconds = 45
	if _, err := s.UpdateSettings(ctx, st); err == nil {
		t.Fatal("TTL 45 must be rejected (not whole minutes)")
	}
	st.OTPTTLSeconds = 90
	if _, err := s.UpdateSettings(ctx, st); err == nil {
		t.Fatal("TTL 90 must be rejected (not whole minutes)")
	}
	st.OTPTTLSeconds = 120
	if _, err := s.UpdateSettings(ctx, st); err != nil {
		t.Fatalf("TTL 120 should be accepted: %v", err)
	}
}

func TestAuditTemplateValidationOnSettingsChange(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	app, _, err := s.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	// Fits with 6 digits (159 chars) but breaks with 8 digits (161 chars).
	body := strings.Repeat("a", 153) + "{code}"
	tpl, err := s.CreateTemplate(ctx, app.ID, "login", "Login", body)
	if err != nil {
		t.Fatalf("template should fit with 6 digits: %v", err)
	}
	st, _ := s.GetSettings(ctx)
	st.OTPCodeDigits = 8
	if _, err := s.UpdateSettings(ctx, st); err == nil {
		t.Fatal("raising digits to 8 must be rejected while template would overflow")
	}
	if got, _ := s.GetSettings(ctx); got.OTPCodeDigits != 6 {
		t.Fatalf("settings rolled back? digits=%d", got.OTPCodeDigits)
	}
	// TTL change: body fits 6 digits + 1-digit minutes (160), breaks at 60 min (161).
	if err := s.DeleteTemplate(ctx, tpl.ID); err != nil {
		t.Fatal(err)
	}
	bodyTTL := strings.Repeat("a", 153) + "{code}{minutes}"
	tpl2, err := s.CreateTemplate(ctx, app.ID, "login", "Login", bodyTTL)
	if err != nil {
		t.Fatalf("template should fit at 5 minutes: %v", err)
	}
	st, _ = s.GetSettings(ctx)
	st.OTPTTLSeconds = 600
	if _, err := s.UpdateSettings(ctx, st); err == nil {
		t.Fatal("raising global TTL to 600 must be rejected while template would overflow")
	}
	ttl := 600
	app.OTPTTLSeconds = &ttl
	if _, err := s.UpdateApp(ctx, app); err == nil {
		t.Fatal("raising app TTL override to 600 must be rejected while template would overflow")
	}
	// A shorter template can be saved and lets both changes pass.
	if _, err := s.UpdateTemplate(ctx, tpl2.ID, "login", "Login", "KHouse: tu codigo es {code}. Vence en {minutes} min."); err != nil {
		t.Fatal(err)
	}
	st, _ = s.GetSettings(ctx)
	st.OTPCodeDigits = 8
	st.OTPTTLSeconds = 600
	if _, err := s.UpdateSettings(ctx, st); err != nil {
		t.Fatalf("short template should allow digits/TTL change: %v", err)
	}
	if _, err := s.UpdateApp(ctx, app); err != nil {
		t.Fatalf("app TTL override should now be accepted: %v", err)
	}
}

func TestAuditExpiryAmbiguityAndLateReconciliation(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557001", true, true, &app.ID)
	if _, err := s.SetDeviceStatus(ctx, dev.ID, "active"); err != nil {
		t.Fatal(err)
	}
	expires := now.UnixMilli() + 60_000
	otpID, jobID := auditInsertJob(t, s, app.ID, "+5355557000", "amb-1", expires)
	att := &SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}
	_, _ = s.MarkAttemptAccepted(ctx, att.ID, now.UnixMilli())
	_, _ = s.MarkAttemptCommitted(ctx, att.ID, now.UnixMilli())
	_, _ = s.MarkAttemptStarted(ctx, att.ID, now.UnixMilli())

	// Past expiry but inside the ambiguity grace: job/attempt stay open, OTP expired.
	*now = now.Add(2 * time.Minute)
	if err := s.ExpireStale(ctx, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	o, _ := s.GetOTPRequest(ctx, otpID)
	j, _ := s.GetJob(ctx, jobID)
	a, _ := s.GetAttempt(ctx, att.ID)
	if o.Status != "expired" || j.Status != "queued" || a.Status != "started" {
		t.Fatalf("during grace: otp=%s job=%s attempt=%s", o.Status, j.Status, a.Status)
	}
	res, _ := s.AttemptReservations(ctx)
	if res.OpenBySim[sim.ID] != 1 || res.OpenByDevice[dev.ID] != 1 {
		t.Fatalf("reservation must stay open during ambiguity: %+v", res)
	}
	// Late SENT reconciles job + cost.
	if ok, err := s.MarkAttemptSent(ctx, att.ID, -1, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("late attempt sent: ok=%v err=%v", ok, err)
	}
	if ok, err := s.MarkJobSent(ctx, jobID, sim.ID, dev.ID, false, 2, 11.11, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("late job sent: ok=%v err=%v", ok, err)
	}
	j, _ = s.GetJob(ctx, jobID)
	if j.Status != "sent" || j.CostCUP == nil || *j.CostCUP != 11.11 || j.SentAt == nil {
		t.Fatalf("job after late SENT: %+v", j)
	}

	// After the grace window an unresolved committed attempt is closed by expiry,
	// but an even later SENT still reconciles the job.
	expires2 := now.UnixMilli() + 60_000
	otp2, job2 := auditInsertJob(t, s, app.ID, "+5355557002", "amb-2", expires2)
	att2 := &SMSAttempt{JobID: job2, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, att2); err != nil {
		t.Fatal(err)
	}
	_, _ = s.MarkAttemptAccepted(ctx, att2.ID, now.UnixMilli())
	_, _ = s.MarkAttemptCommitted(ctx, att2.ID, now.UnixMilli())
	*now = now.Add(2*time.Minute + time.Duration(AmbiguousAttemptGraceMs+1000)*time.Millisecond)
	if err := s.ExpireStale(ctx, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	o2, _ := s.GetOTPRequest(ctx, otp2)
	j2, _ := s.GetJob(ctx, job2)
	a2, _ := s.GetAttempt(ctx, att2.ID)
	if o2.Status != "expired" || j2.Status != "failed" || *j2.FailureCode != "expired" || a2.Status != "failed" {
		t.Fatalf("after grace: otp=%s job=%+v attempt=%s", o2.Status, j2, a2.Status)
	}
	if ok, err := s.MarkJobSent(ctx, job2, sim.ID, dev.ID, false, 2, 11.11, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("very late SENT should reconcile expired-dispatch job: ok=%v err=%v", ok, err)
	}
	j2, _ = s.GetJob(ctx, job2)
	if j2.Status != "sent" || j2.CostCUP == nil || *j2.CostCUP != 11.11 {
		t.Fatalf("reconciled job2: %+v", j2)
	}
}

func TestAuditVerifiedQueuedJobReconciles(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557101", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")
	otpID, jobID := auditInsertJob(t, s, app.ID, "+5355557100", "ver-1", now.UnixMilli()+60_000)
	att := &SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}
	_, _ = s.MarkAttemptAccepted(ctx, att.ID, now.UnixMilli())
	_, _ = s.MarkAttemptCommitted(ctx, att.ID, now.UnixMilli())
	if ok, err := s.MarkOTPVerified(ctx, otpID, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("verify: ok=%v err=%v", ok, err)
	}
	// Advance past expiry: verified OTP + queued job must reconcile as sent/delivered,
	// not become verified+failed.
	*now = now.Add(10 * time.Minute)
	if err := s.ExpireStale(ctx, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	o, _ := s.GetOTPRequest(ctx, otpID)
	j, _ := s.GetJob(ctx, jobID)
	a, _ := s.GetAttempt(ctx, att.ID)
	if o.Status != "verified" || j.Status != "sent" || j.SentAt == nil || j.CostCUP == nil || *j.CostCUP != 1 {
		t.Fatalf("verified reconcile: otp=%s job=%+v attempt=%s", o.Status, j, a.Status)
	}
	if a.Status != "sent" || a.SimID != sim.ID {
		t.Fatalf("attempt after verified reconcile: %+v", a)
	}
}

func TestAuditDispatchFailuresDoNotConsumeLimits(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557201", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")
	for i := 0; i < 2; i++ {
		_, jobID := auditInsertJob(t, s, app.ID, "+5355557200", "fail-"+string(rune('a'+i)), now.UnixMilli()+60_000)
		if ok, err := s.MarkJobFailedDispatch(ctx, jobID, "no_device", now.UnixMilli()); err != nil || !ok {
			t.Fatalf("fail dispatch: ok=%v err=%v", ok, err)
		}
	}
	if last, _ := s.LastOTPRequestTime(ctx, "+5355557200"); last != 0 {
		t.Fatalf("failed dispatch consumed cooldown: last=%d", last)
	}
	if n, _ := s.CountOTPRequestsByPhoneInRange(ctx, "+5355557200", now.UnixMilli()-1, now.UnixMilli()+1); n != 0 {
		t.Fatalf("failed dispatch consumed recipient quota: n=%d", n)
	}
	// A request that reached send still counts.
	_, sentJob := auditInsertJob(t, s, app.ID, "+5355557200", "sent-1", now.UnixMilli()+60_000)
	if ok, err := s.MarkJobSent(ctx, sentJob, sim.ID, dev.ID, false, 1, 1, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("mark sent: ok=%v err=%v", ok, err)
	}
	if last, _ := s.LastOTPRequestTime(ctx, "+5355557200"); last != now.UnixMilli() {
		t.Fatalf("sent request last=%d", last)
	}
	if n, _ := s.CountOTPRequestsByPhoneInRange(ctx, "+5355557200", now.UnixMilli()-1, now.UnixMilli()+1); n != 1 {
		t.Fatalf("sent request count=%d, want 1", n)
	}
}

func TestAuditReservationsAndStartupRecovery(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557301", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")

	// A: accepted only (pre-commit orphan) -> fails safely on restart.
	otpA, jobA := auditInsertJob(t, s, app.ID, "+5355557300", "rec-a", now.UnixMilli()+60_000)
	attA := &SMSAttempt{JobID: jobA, SimID: sim.ID, DeviceID: dev.ID}
	_ = s.CreateAttempt(ctx, attA)
	_, _ = s.MarkAttemptAccepted(ctx, attA.ID, now.UnixMilli())
	// B: committed ambiguous -> stays open.
	otpB, jobB := auditInsertJob(t, s, app.ID, "+5355557301", "rec-b", now.UnixMilli()+60_000)
	attB := &SMSAttempt{JobID: jobB, SimID: sim.ID, DeviceID: dev.ID}
	_ = s.CreateAttempt(ctx, attB)
	_, _ = s.MarkAttemptAccepted(ctx, attB.ID, now.UnixMilli())
	_, _ = s.MarkAttemptCommitted(ctx, attB.ID, now.UnixMilli())
	// C: verified OTP + started attempt -> reconciled sent.
	otpC, jobC := auditInsertJob(t, s, app.ID, "+5355557302", "rec-c", now.UnixMilli()+60_000)
	attC := &SMSAttempt{JobID: jobC, SimID: sim.ID, DeviceID: dev.ID}
	_ = s.CreateAttempt(ctx, attC)
	_, _ = s.MarkAttemptAccepted(ctx, attC.ID, now.UnixMilli())
	_, _ = s.MarkAttemptCommitted(ctx, attC.ID, now.UnixMilli())
	_, _ = s.MarkAttemptStarted(ctx, attC.ID, now.UnixMilli())
	_, _ = s.MarkOTPVerified(ctx, otpC, now.UnixMilli())

	res, _ := s.AttemptReservations(ctx)
	if res.OpenBySim[sim.ID] != 3 || res.OpenByDevice[dev.ID] != 3 {
		t.Fatalf("reservations before recovery: %+v", res)
	}
	if err := s.RecoverOrphanedQueuedJobs(ctx, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	oA, _ := s.GetOTPRequest(ctx, otpA)
	jA, _ := s.GetJob(ctx, jobA)
	aA, _ := s.GetAttempt(ctx, attA.ID)
	if oA.Status != "failed" || jA.Status != "failed" || *jA.FailureCode != "server_restart" || aA.Status != "failed" {
		t.Fatalf("A after recovery: otp=%s job=%+v attempt=%s", oA.Status, jA, aA.Status)
	}
	jB, _ := s.GetJob(ctx, jobB)
	aB, _ := s.GetAttempt(ctx, attB.ID)
	oB, _ := s.GetOTPRequest(ctx, otpB)
	if oB.Status != "pending" || jB.Status != "queued" || aB.Status != "committed" {
		t.Fatalf("B must stay ambiguous: otp=%s job=%s attempt=%s", oB.Status, jB.Status, aB.Status)
	}
	jC, _ := s.GetJob(ctx, jobC)
	oC, _ := s.GetOTPRequest(ctx, otpC)
	if oC.Status != "verified" || jC.Status != "sent" {
		t.Fatalf("C should reconcile sent: otp=%s job=%s", oC.Status, jC.Status)
	}
	res, _ = s.AttemptReservations(ctx)
	if res.OpenBySim[sim.ID] != 1 || res.OpenByDevice[dev.ID] != 1 {
		t.Fatalf("only ambiguous B should remain reserved: %+v", res)
	}
}

func TestAuditMaxEffectiveSMSCostForApp(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	appA, _, _ := s.CreateApp(ctx, "A")
	appB, _, _ := s.CreateApp(ctx, "B")
	settings, _ := s.GetSettings(ctx)
	settings.SMSPriceSaldo = 1
	settings.SaldoPriceCUP = 1 // global 1 CUP
	settings.AllowCrossAppFallback = false
	if _, err := s.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	// Eligible titular SIM for A: global cost 1 CUP.
	devEligible, simEligible := auditAddSim(t, s, "Eligible", "+5355557401", true, true, &appA.ID)
	_, _ = s.SetDeviceStatus(ctx, devEligible.ID, "active")
	// Inactive SIM with 100x override must be ignored.
	devInactive, simInactive := auditAddSim(t, s, "Inactive", "+5355557402", false, true, nil)
	_, _ = s.SetDeviceStatus(ctx, devInactive.ID, "active")
	saldo, cup := 1.0, 100.0
	if _, err := s.UpdateSim(ctx, simInactive.ID, SimUpdate{PhoneNumber: "+5355557402", IsActive: false, DailyLimit: 10, SMSCostSaldoOverride: &saldo, SaldoPriceCUPOverride: &cup}); err != nil {
		t.Fatal(err)
	}
	// Paused device with 100x override must be ignored.
	devPaused, simPaused := auditAddSim(t, s, "Paused", "+5355557403", true, true, nil)
	_, _ = s.SetDeviceStatus(ctx, devPaused.ID, "paused")
	if _, err := s.UpdateSim(ctx, simPaused.ID, SimUpdate{PhoneNumber: "+5355557403", IsActive: true, DailyLimit: 10, SMSCostSaldoOverride: &saldo, SaldoPriceCUPOverride: &cup}); err != nil {
		t.Fatal(err)
	}
	// Active SIM titular of another app with 100x override must be ignored while
	// cross-app fallback is disabled.
	devOther, simOther := auditAddSim(t, s, "Other", "+5355557404", true, true, &appB.ID)
	_, _ = s.SetDeviceStatus(ctx, devOther.ID, "active")
	if _, err := s.UpdateSim(ctx, simOther.ID, SimUpdate{PhoneNumber: "+5355557404", IsActive: true, DailyLimit: 10, SMSCostSaldoOverride: &saldo, SaldoPriceCUPOverride: &cup, TitularAppID: &appB.ID}); err != nil {
		t.Fatal(err)
	}
	got, err := s.MaxEffectiveSMSCostForApp(ctx, settings, appA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("MaxEffectiveSMSCostForApp = %v, want 1 (eligible %d)", got, simEligible.ID)
	}
	// If the eligible SIM itself has a high override, it is respected.
	highSaldo, highCUP := 2.0, 25.0
	if _, err := s.UpdateSim(ctx, simEligible.ID, SimUpdate{PhoneNumber: "+5355557401", IsActive: true, DailyLimit: 10, SMSCostSaldoOverride: &highSaldo, SaldoPriceCUPOverride: &highCUP, TitularAppID: &appA.ID}); err != nil {
		t.Fatal(err)
	}
	got, err = s.MaxEffectiveSMSCostForApp(ctx, settings, appA.ID)
	if err != nil || got != 50 {
		t.Fatalf("eligible override cost = %v err=%v, want 50", got, err)
	}
}

func TestAuditLateSentReconcilesRawCodeOnAlreadySentAttempt(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557601", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")
	_, jobID := auditInsertJob(t, s, app.ID, "+5355557600", "raw-1", now.UnixMilli()+60_000)
	att := &SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkAttemptSent(ctx, att.ID, 0, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("first sent: ok=%v err=%v", ok, err)
	}
	// Replay with corrected raw code is idempotent for state (returns false) but
	// reconciles the stored raw code.
	if ok, err := s.MarkAttemptSent(ctx, att.ID, -1, now.UnixMilli()); err != nil || ok {
		t.Fatalf("replay sent: ok=%v err=%v, want false nil", ok, err)
	}
	got, _ := s.GetAttempt(ctx, att.ID)
	if got.Status != "sent" || got.SentResultCode == nil || *got.SentResultCode != -1 {
		t.Fatalf("raw code not reconciled: %+v", got)
	}
}

func TestAuditDeleteOTPRequestTerminalOnly(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557605", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")

	pendingOTP, _ := auditInsertJob(t, s, app.ID, "+5355557606", "pending-del", now.UnixMilli()+60_000)
	if err := s.DeleteOTPRequest(ctx, pendingOTP); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete pending: err=%v, want ErrConflict", err)
	}
	if _, err := s.GetOTPRequest(ctx, pendingOTP); err != nil {
		t.Fatalf("pending request must survive rejected delete: %v", err)
	}

	terminalOTP, terminalJob := auditInsertJob(t, s, app.ID, "+5355557607", "terminal-del", now.UnixMilli()+60_000)
	att := &SMSAttempt{JobID: terminalJob, SimID: sim.ID, DeviceID: dev.ID}
	if err := s.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkJobSent(ctx, terminalJob, sim.ID, dev.ID, false, 2, 11.11, now.UnixMilli()); err != nil || !ok {
		t.Fatalf("mark sent: ok=%v err=%v", ok, err)
	}
	// Sent but still pending verification: it is not terminal yet.
	if err := s.DeleteOTPRequest(ctx, terminalOTP); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete sent-pending request: err=%v, want ErrConflict", err)
	}
	if _, err := s.MarkOTPVerified(ctx, terminalOTP, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteOTPRequest(ctx, terminalOTP); err != nil {
		t.Fatalf("delete terminal: %v", err)
	}
	if _, err := s.GetOTPRequest(ctx, terminalOTP); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted request still present: err=%v", err)
	}
	if _, err := s.GetJob(ctx, terminalJob); !errors.Is(err, ErrNotFound) {
		t.Fatalf("job did not cascade: err=%v", err)
	}
	var attempts int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sms_attempts WHERE id = ?`, att.ID).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("attempt did not cascade: count=%d err=%v", attempts, err)
	}
	if err := s.DeleteOTPRequest(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: err=%v, want ErrNotFound", err)
	}
}

func TestAuditPurgeOldOTPRequests(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	app, _, _ := s.CreateApp(ctx, "KHouse")
	dev, sim := auditAddSim(t, s, "Dev", "+5355557503", true, true, &app.ID)
	_, _ = s.SetDeviceStatus(ctx, dev.ID, "active")
	old := now.AddDate(0, 0, -120).UnixMilli()
	oldOTP, oldJob := auditInsertJob(t, s, app.ID, "+5355557500", "old", old+120_000)
	if _, err := s.DB().ExecContext(ctx, `UPDATE otp_requests SET created_at = ? WHERE id = ?`, old, oldOTP); err != nil {
		t.Fatal(err)
	}
	_, _ = s.MarkJobFailedDispatch(ctx, oldJob, "no_device", old)
	recentOTP, recentJob := auditInsertJob(t, s, app.ID, "+5355557501", "recent", now.UnixMilli()+60_000)
	_, _ = s.MarkJobSent(ctx, recentJob, sim.ID, dev.ID, false, 1, 1, now.UnixMilli())
	pendingOTP, _ := auditInsertJob(t, s, app.ID, "+5355557502", "old-pending", now.UnixMilli()+60_000)
	// Force pending request old to check it is preserved while pending.
	if _, err := s.DB().ExecContext(ctx, `UPDATE otp_requests SET created_at = ? WHERE id = ?`, old, pendingOTP); err != nil {
		t.Fatal(err)
	}
	cutoff := now.AddDate(0, 0, -90).UnixMilli()
	n, err := s.PurgeOldOTPRequests(ctx, cutoff)
	if err != nil || n != 1 {
		t.Fatalf("purged=%d err=%v, want 1", n, err)
	}
	if _, err := s.GetOTPRequest(ctx, oldOTP); err == nil {
		t.Fatal("old terminal request should be purged")
	}
	if _, err := s.GetJob(ctx, oldJob); err == nil {
		t.Fatal("old job should cascade with request")
	}
	if _, err := s.GetOTPRequest(ctx, recentOTP); err != nil {
		t.Fatalf("recent request preserved: %v", err)
	}
	if _, err := s.GetOTPRequest(ctx, pendingOTP); err != nil {
		t.Fatalf("pending request preserved: %v", err)
	}
}
