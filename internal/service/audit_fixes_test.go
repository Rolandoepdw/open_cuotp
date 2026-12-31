package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func TestAuditFailedDispatchDoesNotConsumeCooldownOrRecipientQuota(t *testing.T) {
	ctx := context.Background()
	fx := newSvcFixture(t)
	settings, _ := fx.st.GetSettings(ctx)
	settings.ResendCooldownSeconds = 60
	settings.MaxOTPPerRecipientPerDay = 1
	if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	fx.fake.setMode("failed", "no_device")
	phone := "+5355558001"
	if _, e := fx.send(t, phone, "login", "nd-1"); e == nil || e.Code != "no_device" {
		t.Fatalf("first failed dispatch err=%+v", e)
	}
	if !strings.Contains(fx.svc.disp.(*fakeDispatcher).calls[0].JobID, "job_") {
		t.Fatal("expected a dispatched job")
	}
	// The 503 consumed neither cooldown nor the recipient's daily quota.
	fx.fake.setMode("sent", "")
	res, e := fx.send(t, phone, "login", "nd-2")
	if e != nil || res.Status != "sent" {
		t.Fatalf("retry after failed dispatch: res=%+v err=%+v", res, e)
	}
	// And the failed Idempotency-Key is terminal with explicit guidance.
	fx.fake.setMode("failed", "no_device")
	if _, e := fx.send(t, "+5355558002", "login", "nd-3"); e == nil || e.Code != "no_device" {
		t.Fatalf("nd-3: %+v", e)
	}
	_, e = fx.send(t, "+5355558002", "login", "nd-3")
	if e == nil || e.Code != "no_device" || !strings.Contains(e.Message, "nueva Idempotency-Key") {
		t.Fatalf("503 replay message must tell client to use a new key: %+v", e)
	}
}

func TestAuditIneligibleSIMOverridesDoNotBlockBudget(t *testing.T) {
	ctx := context.Background()
	fx := newSvcFixture(t)
	settings, _ := fx.st.GetSettings(ctx)
	settings.SMSPriceSaldo = 1
	settings.SaldoPriceCUP = 1 // eligible titular SIM costs 1 CUP
	settings.ResendCooldownSeconds = 0
	settings.AllowCrossAppFallback = false
	if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	app := fx.app
	app.DailyBudgetCUP = 50
	updated, err := fx.st.UpdateApp(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	fx.app = updated
	one, hundred := 1.0, 100.0
	// Inactive SIM with 100 CUP override.
	dev1, _ := fx.st.CreateDevice(ctx, "Old1")
	_ = fx.st.ApplyTelemetry(ctx, dev1.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true}}})
	sims1, _ := fx.st.ListSimsByDevice(ctx, dev1.ID)
	if _, err := fx.st.UpdateSim(ctx, sims1[0].ID, store.SimUpdate{IsActive: false, DailyLimit: 10, SMSCostSaldoOverride: &one, SaldoPriceCUPOverride: &hundred}); err != nil {
		t.Fatal(err)
	}
	// Paused device with active SIM and 100 CUP override.
	dev2, _ := fx.st.CreateDevice(ctx, "Old2")
	_ = fx.st.ApplyTelemetry(ctx, dev2.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true}}})
	_, _ = fx.st.SetDeviceStatus(ctx, dev2.ID, "active")
	sims2, _ := fx.st.ListSimsByDevice(ctx, dev2.ID)
	if _, err := fx.st.UpdateSim(ctx, sims2[0].ID, store.SimUpdate{PhoneNumber: "+5355558101", IsActive: true, DailyLimit: 10, SMSCostSaldoOverride: &one, SaldoPriceCUPOverride: &hundred}); err != nil {
		t.Fatal(err)
	}
	_, _ = fx.st.SetDeviceStatus(ctx, dev2.ID, "paused")
	fx.fake.setMode("sent", "")
	res, e := fx.send(t, "+5355558100", "login", "budget-elig")
	if e != nil || res.Status != "sent" {
		t.Fatalf("ineligible SIM overrides must not block budget: res=%+v err=%+v", res, e)
	}
}

func TestAuditReplaySurvivesAllowedPrefixChange(t *testing.T) {
	ctx := context.Background()
	fx := newSvcFixture(t)
	fx.fake.setMode("sent", "")
	first, e := fx.send(t, "+5355558200", "login", "prefix-1")
	if e != nil || first.Status != "sent" {
		t.Fatalf("first: %+v %+v", first, e)
	}
	settings, _ := fx.st.GetSettings(ctx)
	settings.AllowedPrefixes = "+506"
	if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	replay, e := fx.send(t, "+5355558200", "login", "prefix-1")
	if e != nil || !replay.Replay || replay.RequestID != first.RequestID {
		t.Fatalf("replay after prefix change: %+v err=%+v", replay, e)
	}
	if calls := fx.fake.count(); calls != 1 {
		t.Fatalf("replay dispatched again: calls=%d", calls)
	}
	if _, e := fx.send(t, "+5355558201", "login", "prefix-2"); e == nil || e.Code != "disallowed_prefix" {
		t.Fatalf("new phone with disallowed prefix: %+v", e)
	}
}

func TestAuditExpiredUnsentOTPIsDeterministic(t *testing.T) {
	ctx := context.Background()
	// Branch A: Verify before ExpireStale.
	fxA := newSvcFixture(t)
	fxA.fake.setMode("pending", "")
	fxA.svc.SetAPIWait(20 * time.Millisecond)
	resA, e := fxA.send(t, "+5355558300", "login", "exp-a")
	if e != nil || resA.Status != "pending" {
		t.Fatalf("send pending: %+v %+v", resA, e)
	}
	*fxA.clock = fxA.clock.Add(5 * time.Minute)
	if _, e := fxA.verify(t, resA.RequestID, "000000"); e == nil || e.Code != "otp_expired" || e.Status != 410 {
		t.Fatalf("verify before ExpireStale: %+v", e)
	}
	if err := fxA.st.ExpireStale(ctx, fxA.clock.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	oA, _ := fxA.st.GetOTPRequest(ctx, resA.RequestID)
	jA, _ := fxA.st.GetJobByRequestID(ctx, resA.RequestID)
	statusA, e := fxA.svc.GetRequestStatus(ctx, fxA.app.ID, resA.RequestID)
	if oA.Status != "expired" || jA.Status != "failed" || e != nil || statusA.Status != "expired" || statusA.SendStatus != "failed" {
		t.Fatalf("branch A: otp=%s job=%s status=%+v err=%+v", oA.Status, jA.Status, statusA, e)
	}
	// Branch B: ExpireStale before Verify.
	fxB := newSvcFixture(t)
	fxB.fake.setMode("pending", "")
	fxB.svc.SetAPIWait(20 * time.Millisecond)
	resB, e := fxB.send(t, "+5355558301", "login", "exp-b")
	if e != nil || resB.Status != "pending" {
		t.Fatalf("send pending B: %+v %+v", resB, e)
	}
	*fxB.clock = fxB.clock.Add(5 * time.Minute)
	if err := fxB.st.ExpireStale(ctx, fxB.clock.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, e := fxB.verify(t, resB.RequestID, "000000"); e == nil || e.Code != "otp_expired" || e.Status != 410 {
		t.Fatalf("verify after ExpireStale: %+v", e)
	}
	oB, _ := fxB.st.GetOTPRequest(ctx, resB.RequestID)
	jB, _ := fxB.st.GetJobByRequestID(ctx, resB.RequestID)
	if oB.Status != "expired" || jB.Status != "failed" {
		t.Fatalf("branch B: otp=%s job=%s", oB.Status, jB.Status)
	}
}
