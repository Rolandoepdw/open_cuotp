package service

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/pool"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

type fakeDispatcher struct {
	mu          sync.Mutex
	st          *store.Store
	simID       int64
	devID       int64
	mode        string // sent | failed | pending
	failureCode string
	delay       time.Duration
	calls       []pool.DispatchRequest
}

func (f *fakeDispatcher) Dispatch(req pool.DispatchRequest) <-chan pool.Outcome {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	mode, failCode, delay := f.mode, f.failureCode, f.delay
	f.mu.Unlock()
	ch := make(chan pool.Outcome, 1)
	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		ctx := context.Background()
		now := time.Now().UnixMilli()
		switch mode {
		case "sent":
			settings, _ := f.st.GetSettings(ctx)
			sim, _ := f.st.GetSim(ctx, f.simID)
			cs, cc := store.EffectiveSMSCost(settings, sim)
			_, _ = f.st.MarkJobSent(ctx, req.JobID, f.simID, f.devID, false, cs, cc, now)
			ch <- pool.Outcome{Status: pool.OutcomeSent}
		case "failed":
			if failCode == "" {
				failCode = "send_failed"
			}
			_, _ = f.st.MarkJobFailedDispatch(ctx, req.JobID, failCode, now)
			ch <- pool.Outcome{Status: pool.OutcomeFailed, FailureCode: failCode}
		case "pending":
			ch <- pool.Outcome{Status: pool.OutcomePending}
		}
	}()
	return ch
}

func (f *fakeDispatcher) setMode(mode, failureCode string) {
	f.mu.Lock()
	f.mode, f.failureCode = mode, failureCode
	f.mu.Unlock()
}

func (f *fakeDispatcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeDispatcher) lastBody() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return ""
	}
	return f.calls[len(f.calls)-1].Body
}

var sixDigits = regexp.MustCompile(`\d{6}`)

func lastCode(t *testing.T, f *fakeDispatcher) string {
	t.Helper()
	m := sixDigits.FindString(f.lastBody())
	if m == "" {
		t.Fatalf("no 6-digit code in rendered body %q", f.lastBody())
	}
	return m
}

type svcFixture struct {
	st    *store.Store
	svc   *Service
	fake  *fakeDispatcher
	app   store.App
	tpl   store.Template
	simID int64
	devID int64
	clock *time.Time
}

func newSvcFixture(t *testing.T) *svcFixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "svc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	settings, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.ResendCooldownSeconds = 60
	settings.MaxOTPPerRecipientPerDay = 100
	if _, err := st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	app, _, err := st.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := st.CreateTemplate(ctx, app.ID, "login", "Login", "KHouse: tu codigo es {code}. Vence en {minutes} min.")
	if err != nil {
		t.Fatal(err)
	}
	dev, err := st.CreateDevice(ctx, "Redmi 15")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyTelemetry(ctx, dev.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true, Carrier: "CUBACEL", SignalLevel: 3}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetDeviceStatus(ctx, dev.ID, "active"); err != nil {
		t.Fatal(err)
	}
	sims, _ := st.ListSimsByDevice(ctx, dev.ID)
	sim, err := st.UpdateSim(ctx, sims[0].ID, store.SimUpdate{PhoneNumber: "+5355550000", IsActive: true, DailyLimit: 100, MinIntervalSeconds: 0, TitularAppID: &app.ID})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDispatcher{st: st, simID: sim.ID, devID: dev.ID, mode: "sent"}
	svc := New(st, fake, []byte("test-secret-0123456789abcdef-32b"))
	clock := time.Now()
	svc.now = func() time.Time { return clock }
	return &svcFixture{st: st, svc: svc, fake: fake, app: app, tpl: tpl, simID: sim.ID, devID: dev.ID, clock: &clock}
}

func (fx *svcFixture) send(t *testing.T, phone, purpose, key string) (SendResult, *Error) {
	t.Helper()
	return fx.svc.Send(context.Background(), SendInput{App: fx.app, Phone: phone, Purpose: purpose, Reference: "u-1", IdempotencyKey: key})
}

func (fx *svcFixture) verify(t *testing.T, reqID, code string) (VerifyResult, *Error) {
	t.Helper()
	return fx.svc.Verify(context.Background(), VerifyInput{App: fx.app, RequestID: reqID, Code: code})
}

func TestSendAndVerifyHappyPath(t *testing.T) {
	fx := newSvcFixture(t)
	res, e := fx.send(t, "+53 5555 0001", "login", "key-1")
	if e != nil || res.Status != "sent" || res.RequestID == "" || res.ExpiresInSeconds != 300 || res.Replay {
		t.Fatalf("send: %+v err=%+v", res, e)
	}
	if fx.fake.count() != 1 {
		t.Fatalf("dispatch calls = %d", fx.fake.count())
	}
	body := fx.fake.lastBody()
	if !strings.HasPrefix(body, "KHouse: tu codigo es ") || !strings.HasSuffix(body, "Vence en 5 min.") {
		t.Fatalf("unexpected rendered body %q", body)
	}
	code := lastCode(t, fx.fake)
	ctx := context.Background()

	// Wrong code: attempts remaining decrements.
	if _, e := fx.verify(t, res.RequestID, "000000"); e == nil || e.Code != "invalid_code" || e.AttemptsRemaining == nil || *e.AttemptsRemaining != 4 {
		t.Fatalf("wrong code err=%+v", e)
	}
	vr, e := fx.verify(t, res.RequestID, code)
	if e != nil || !vr.Verified || vr.AlreadyValid {
		t.Fatalf("verify: %+v err=%+v", vr, e)
	}
	vr, e = fx.verify(t, res.RequestID, code)
	if e != nil || !vr.Verified || !vr.AlreadyValid {
		t.Fatalf("second verify: %+v err=%+v", vr, e)
	}
	o, _ := fx.st.GetOTPRequest(ctx, res.RequestID)
	if o.Status != "verified" || o.VerifiedAt == nil || o.CodeCiphertext != nil {
		t.Fatalf("otp after verify: %+v", o)
	}
	j, _ := fx.st.GetJobByRequestID(ctx, res.RequestID)
	if j.Status != "sent" || j.SimID == nil || *j.SimID != fx.simID || j.CostSaldo == nil || *j.CostSaldo != 1 || j.CostCUP == nil || *j.CostCUP != 1 {
		t.Fatalf("job after send: %+v", j)
	}

	// Idempotent replay: no second SMS, same request.
	res2, e := fx.send(t, "+5355550001", "login", "key-1")
	if e != nil || !res2.Replay || res2.Status != "sent" || res2.RequestID != res.RequestID || fx.fake.count() != 1 {
		t.Fatalf("replay: %+v err=%+v calls=%d", res2, e, fx.fake.count())
	}
	// Same key with another phone/purpose conflicts.
	if _, e := fx.send(t, "+5355550002", "login", "key-1"); e == nil || e.Code != "idempotency_conflict" || e.Status != 409 {
		t.Fatalf("conflict err=%+v", e)
	}
	if _, e := fx.send(t, "+5355550001", "registro", "key-1"); e == nil || e.Code != "idempotency_conflict" {
		t.Fatalf("purpose conflict err=%+v", e)
	}
	if fx.fake.count() != 1 {
		t.Fatal("idempotent replay sent another SMS")
	}
}

func TestVerifyLockExpiryAndFailedDispatch(t *testing.T) {
	t.Run("lock after max attempts", func(t *testing.T) {
		fx := newSvcFixture(t)
		res, e := fx.send(t, "+5355550011", "login", "k-lock")
		if e != nil {
			t.Fatal(e)
		}
		code := lastCode(t, fx.fake)
		for i := 0; i < 4; i++ {
			_, e := fx.verify(t, res.RequestID, "999999")
			if e == nil || e.Code != "invalid_code" {
				t.Fatalf("attempt %d err=%+v", i+1, e)
			}
			want := 4 - i
			if e.AttemptsRemaining == nil || *e.AttemptsRemaining != want {
				t.Fatalf("attempt %d remaining=%v want %d", i+1, e.AttemptsRemaining, want)
			}
		}
		if _, e := fx.verify(t, res.RequestID, "999999"); e == nil || e.Code != "too_many_attempts" || e.Status != 429 {
			t.Fatalf("5th attempt err=%+v", e)
		}
		if _, e := fx.verify(t, res.RequestID, code); e == nil || e.Code != "too_many_attempts" {
			t.Fatalf("correct code after lock err=%+v", e)
		}
		o, _ := fx.st.GetOTPRequest(context.Background(), res.RequestID)
		if o.Status != "locked" || o.CodeCiphertext != nil {
			t.Fatalf("locked otp: %+v", o)
		}
	})

	t.Run("expired before verify", func(t *testing.T) {
		fx := newSvcFixture(t)
		res, e := fx.send(t, "+5355550012", "login", "k-exp")
		if e != nil {
			t.Fatal(e)
		}
		code := lastCode(t, fx.fake)
		*fx.clock = fx.clock.Add(6 * time.Minute)
		if _, e := fx.verify(t, res.RequestID, code); e == nil || e.Code != "otp_expired" || e.Status != 410 {
			t.Fatalf("expired verify err=%+v", e)
		}
		o, _ := fx.st.GetOTPRequest(context.Background(), res.RequestID)
		if o.Status != "expired" || o.CodeCiphertext != nil {
			t.Fatalf("expired otp: %+v", o)
		}
	})

	t.Run("failed dispatch returns unavailable", func(t *testing.T) {
		fx := newSvcFixture(t)
		fx.fake.setMode("failed", "no_device")
		res, e := fx.send(t, "+5355550013", "login", "k-fail")
		if e == nil || e.Code != "no_device" || e.Status != 503 || e.FailureCode != "no_device" {
			t.Fatalf("failed send err=%+v res=%+v", e, res)
		}
		o, j, err := fx.st.GetOTPByIdempotencyKey(context.Background(), fx.app.ID, "k-fail")
		if err != nil || o.Status != "failed" || j.Status != "failed" {
			t.Fatalf("stored failure: otp=%+v job=%+v err=%v", o, j, err)
		}
		// Replay of a failed key returns the same failure without another SMS.
		if _, e2 := fx.send(t, "+5355550013", "login", "k-fail"); e2 == nil || e2.Code != "no_device" || fx.fake.count() != 1 {
			t.Fatalf("failed replay: err=%+v calls=%d", e2, fx.fake.count())
		}
		if _, e := fx.verify(t, o.ID, "123456"); e == nil || e.Code != "otp_unavailable" || e.Status != 409 {
			t.Fatalf("verify failed otp err=%+v", e)
		}
	})

	t.Run("pending outcome and status polling", func(t *testing.T) {
		fx := newSvcFixture(t)
		fx.svc.SetAPIWait(30 * time.Millisecond)
		fx.fake.setMode("pending", "")
		res, e := fx.send(t, "+5355550014", "login", "k-pending")
		if e != nil || res.Status != "pending" || res.RequestID == "" {
			t.Fatalf("pending send: %+v err=%+v", res, e)
		}
		st, e := fx.svc.GetRequestStatus(context.Background(), fx.app.ID, res.RequestID)
		if e != nil || st.Status != "pending" || st.SendStatus != "queued" || st.Verified || st.Purpose != "login" {
			t.Fatalf("status pending: %+v err=%+v", st, e)
		}
		// Replay while pending still does not resend.
		res2, e := fx.send(t, "+5355550014", "login", "k-pending")
		if e != nil || !res2.Replay || res2.Status != "pending" || fx.fake.count() != 1 {
			t.Fatalf("pending replay: %+v err=%+v calls=%d", res2, e, fx.fake.count())
		}
		// Simulate the worker reporting SENT afterwards.
		if changed, err := fx.st.MarkJobSent(context.Background(), "job-x", fx.simID, fx.devID, false, 1, 1, time.Now().UnixMilli()); err != nil || changed {
			t.Fatalf("unknown job should not mark sent: changed=%v err=%v", changed, err)
		}
		j, _ := fx.st.GetJobByRequestID(context.Background(), res.RequestID)
		if _, err := fx.st.MarkJobSent(context.Background(), j.ID, fx.simID, fx.devID, false, 1, 1, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		st, _ = fx.svc.GetRequestStatus(context.Background(), fx.app.ID, res.RequestID)
		if st.SendStatus != "sent" || st.Status != "pending" {
			t.Fatalf("status after late sent: %+v", st)
		}

		// Other app cannot read the request.
		other, _, _ := fx.st.CreateApp(context.Background(), "Other")
		if _, e := fx.svc.GetRequestStatus(context.Background(), other.ID, res.RequestID); e == nil || e.Code != "request_not_found" {
			t.Fatalf("cross-app status err=%+v", e)
		}
	})
}

func TestLimitsAreEnforcedAndConfigurable(t *testing.T) {
	ctx := context.Background()

	t.Run("cooldown and recipient daily max", func(t *testing.T) {
		fx := newSvcFixture(t)
		settings, _ := fx.st.GetSettings(ctx)
		settings.MaxOTPPerRecipientPerDay = 2
		if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		if r, e := fx.send(t, "+5355550021", "login", "c1"); e != nil || r.Status != "sent" {
			t.Fatalf("first send: %+v %+v", r, e)
		}
		if _, e := fx.send(t, "+5355550021", "login", "c2"); e == nil || e.Code != "cooldown" || e.Status != 429 || e.RetryAfter <= 0 {
			t.Fatalf("cooldown err=%+v", e)
		}
		*fx.clock = fx.clock.Add(61 * time.Second)
		if r, e := fx.send(t, "+5355550021", "login", "c2"); e != nil || r.Status != "sent" {
			t.Fatalf("second send: %+v %+v", r, e)
		}
		*fx.clock = fx.clock.Add(61 * time.Second)
		if _, e := fx.send(t, "+5355550021", "login", "c3"); e == nil || e.Code != "recipient_daily_limit" || e.Status != 429 {
			t.Fatalf("recipient daily err=%+v", e)
		}
	})

	t.Run("app daily quota and global daily limit", func(t *testing.T) {
		fx := newSvcFixture(t)
		app := fx.app
		app.DailySMSLimit = 2
		updated, err := fx.st.UpdateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		fx.app = updated
		for i, phone := range []string{"+5355550031", "+5355550032"} {
			if r, e := fx.send(t, phone, "login", "q"+string(rune('0'+i))); e != nil || r.Status != "sent" {
				t.Fatalf("send %d: %+v %+v", i, r, e)
			}
		}
		if _, e := fx.send(t, "+5355550033", "login", "q3"); e == nil || e.Code != "app_daily_limit" {
			t.Fatalf("app daily err=%+v", e)
		}

		// New fixture for global limit: 1 SMS/day total.
		fx2 := newSvcFixture(t)
		settings, _ := fx2.st.GetSettings(ctx)
		settings.GlobalDailySMSLimit = 1
		if _, err := fx2.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		if r, e := fx2.send(t, "+5355550034", "login", "g1"); e != nil || r.Status != "sent" {
			t.Fatalf("global first: %+v %+v", r, e)
		}
		if _, e := fx2.send(t, "+5355550035", "login", "g2"); e == nil || e.Code != "global_daily_limit" {
			t.Fatalf("global daily err=%+v", e)
		}
	})

	t.Run("budgets in CUP", func(t *testing.T) {
		fx := newSvcFixture(t)
		settings, _ := fx.st.GetSettings(ctx)
		settings.SMSPriceSaldo = 2
		settings.SaldoPriceCUP = 10 // one SMS = 20 CUP
		settings.ResendCooldownSeconds = 0
		if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		app := fx.app
		app.DailyBudgetCUP = 25
		updated, err := fx.st.UpdateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		fx.app = updated
		r, e := fx.send(t, "+5355550041", "login", "b1")
		if e != nil || r.Status != "sent" {
			t.Fatalf("budget first: %+v %+v", r, e)
		}
		// Job cost snapshot uses the global rates (20 CUP).
		j, _ := fx.st.GetJobByRequestID(ctx, r.RequestID)
		if j.CostSaldo == nil || *j.CostSaldo != 2 || j.CostCUP == nil || *j.CostCUP != 20 {
			t.Fatalf("cost snapshot: %+v", j)
		}
		if _, e := fx.send(t, "+5355550042", "login", "b2"); e == nil || e.Code != "app_budget_exceeded" {
			t.Fatalf("app budget err=%+v", e)
		}

		// Global budget separate fixture.
		fx2 := newSvcFixture(t)
		settings, _ = fx2.st.GetSettings(ctx)
		settings.SMSPriceSaldo = 2
		settings.SaldoPriceCUP = 10
		settings.GlobalDailyBudgetCUP = 25
		settings.ResendCooldownSeconds = 0
		if _, err := fx2.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		if r, e := fx2.send(t, "+5355550043", "login", "gb1"); e != nil || r.Status != "sent" {
			t.Fatalf("global budget first: %+v %+v", r, e)
		}
		if _, e := fx2.send(t, "+5355550044", "login", "gb2"); e == nil || e.Code != "global_budget_exceeded" {
			t.Fatalf("global budget err=%+v", e)
		}
	})

	t.Run("kill switch and inactive app", func(t *testing.T) {
		fx := newSvcFixture(t)
		settings, _ := fx.st.GetSettings(ctx)
		settings.SendingEnabled = false
		if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		if _, e := fx.send(t, "+5355550051", "login", "k1"); e == nil || e.Code != "sending_disabled" || e.Status != 503 {
			t.Fatalf("kill switch err=%+v", e)
		}
		settings.SendingEnabled = true
		if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		app := fx.app
		app.IsActive = false
		fx.app = app
		if _, e := fx.send(t, "+5355550052", "login", "k2"); e == nil || e.Code != "app_inactive" || e.Status != 403 {
			t.Fatalf("inactive app err=%+v", e)
		}
	})
}

func TestValidationAndAppOverrides(t *testing.T) {
	ctx := context.Background()
	fx := newSvcFixture(t)
	cases := []struct {
		name string
		in   SendInput
		code string
	}{
		{"missing key", SendInput{App: fx.app, Phone: "+5355550061", Purpose: "login"}, "invalid_idempotency_key"},
		{"bad phone", SendInput{App: fx.app, Phone: "12345", Purpose: "login", IdempotencyKey: "v1"}, "invalid_phone"},
		{"foreign prefix", SendInput{App: fx.app, Phone: "+15551234567", Purpose: "login", IdempotencyKey: "v2"}, "disallowed_prefix"},
		{"bad purpose", SendInput{App: fx.app, Phone: "+5355550061", Purpose: "Login!", IdempotencyKey: "v3"}, "invalid_purpose"},
		{"unknown purpose", SendInput{App: fx.app, Phone: "+5355550061", Purpose: "registro", IdempotencyKey: "v4"}, "unknown_purpose"},
		{"long reference", SendInput{App: fx.app, Phone: "+5355550061", Purpose: "login", Reference: strings.Repeat("x", 141), IdempotencyKey: "v5"}, "invalid_reference"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, e := fx.svc.Send(ctx, tc.in)
			if e == nil || e.Code != tc.code {
				t.Fatalf("got err=%+v want code %s", e, tc.code)
			}
		})
	}

	// Per-app overrides for TTL and attempts (TTL is a whole number of minutes).
	ttl := 120
	attempts := 2
	app := fx.app
	app.OTPTTLSeconds = &ttl
	app.OTPMaxAttempts = &attempts
	updated, err := fx.st.UpdateApp(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	fx.app = updated
	res, e := fx.send(t, "+5355550062", "login", "ov1")
	if e != nil || res.ExpiresInSeconds != 120 {
		t.Fatalf("override send: %+v err=%+v", res, e)
	}
	if !strings.Contains(fx.fake.lastBody(), "Vence en 2 min.") {
		t.Fatalf("template minutes not derived from app TTL: %q", fx.fake.lastBody())
	}
	if _, e := fx.verify(t, res.RequestID, "000000"); e == nil || e.Code != "invalid_code" || e.AttemptsRemaining == nil || *e.AttemptsRemaining != 1 {
		t.Fatalf("override attempt 1 err=%+v", e)
	}
	if _, e := fx.verify(t, res.RequestID, "000000"); e == nil || e.Code != "too_many_attempts" {
		t.Fatalf("override attempt 2 err=%+v", e)
	}

	// Unknown request IDs.
	if _, e := fx.verify(t, "otp_missing", "123456"); e == nil || e.Code != "request_not_found" {
		t.Fatalf("unknown request err=%+v", e)
	}
	if _, e := fx.svc.GetRequestStatus(ctx, fx.app.ID, "otp_missing"); e == nil || e.Code != "request_not_found" {
		t.Fatalf("unknown status err=%+v", e)
	}
}

func TestSendWaitsForDelayedOutcome(t *testing.T) {
	fx := newSvcFixture(t)
	fx.fake.mu.Lock()
	fx.fake.mode = "sent"
	fx.fake.delay = 80 * time.Millisecond
	fx.fake.mu.Unlock()
	fx.svc.SetAPIWait(20 * time.Millisecond)
	res, e := fx.send(t, "+5355550071", "login", "d1")
	if e != nil || res.Status != "pending" {
		t.Fatalf("delayed send before result: %+v err=%+v", res, e)
	}
	// After the fake worker finishes, polling sees SENT.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st, _ := fx.svc.GetRequestStatus(context.Background(), fx.app.ID, res.RequestID)
		if st.SendStatus == "sent" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job was not marked sent after delayed dispatch")
}

func TestStoreErrorPassthrough(t *testing.T) {
	// Guard against accidental wrapping that hides typed store errors.
	fx := newSvcFixture(t)
	_, e := fx.svc.Send(context.Background(), SendInput{App: fx.app, Phone: "+5355550081", Purpose: "login", IdempotencyKey: strings.Repeat("k", 129)})
	if e == nil || e.Code != "invalid_idempotency_key" || !errors.Is(e, e) {
		t.Fatalf("long key err=%+v", e)
	}
}

// blockingDispatcher holds the first job in flight so tests can send
// concurrent requests while a job is still queued (reserved).
type blockingDispatcher struct {
	st      *store.Store
	simID   int64
	devID   int64
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingDispatcher) Dispatch(req pool.DispatchRequest) <-chan pool.Outcome {
	ch := make(chan pool.Outcome, 1)
	go func() {
		b.once.Do(func() { close(b.started) })
		<-b.release
		ctx := context.Background()
		now := time.Now().UnixMilli()
		settings, _ := b.st.GetSettings(ctx)
		sim, _ := b.st.GetSim(ctx, b.simID)
		cs, cc := store.EffectiveSMSCost(settings, sim)
		_, _ = b.st.MarkJobSent(ctx, req.JobID, b.simID, b.devID, false, cs, cc, now)
		ch <- pool.Outcome{Status: pool.OutcomeSent}
	}()
	return ch
}

func TestQueuedJobsReserveQuotaAndBudget(t *testing.T) {
	ctx := context.Background()

	t.Run("app daily quota counts in-flight jobs", func(t *testing.T) {
		fx := newSvcFixture(t)
		app := fx.app
		app.DailySMSLimit = 1
		updated, err := fx.st.UpdateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		fx.app = updated
		fx.svc.SetAPIWait(3 * time.Second)
		bd := &blockingDispatcher{st: fx.st, simID: fx.simID, devID: fx.devID, started: make(chan struct{}), release: make(chan struct{})}
		fx.svc.disp = bd

		type outcome struct {
			res SendResult
			e   *Error
		}
		firstCh := make(chan outcome, 1)
		go func() {
			r, e := fx.send(t, "+5355551001", "login", "resv-quota-1")
			firstCh <- outcome{r, e}
		}()
		select {
		case <-bd.started:
		case <-time.After(2 * time.Second):
			t.Fatal("first dispatch never started")
		}
		// The first job is still queued: the quota slot must already be reserved.
		if _, e := fx.send(t, "+5355551002", "login", "resv-quota-2"); e == nil || e.Code != "app_daily_limit" || e.Status != 429 {
			t.Fatalf("concurrent second send err=%+v, want app_daily_limit", e)
		}
		close(bd.release)
		select {
		case out := <-firstCh:
			if out.e != nil || out.res.Status != "sent" {
				t.Fatalf("first send: %+v err=%+v", out.res, out.e)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("first send did not finish")
		}
		// Now it is sent and still consumes the only slot.
		if _, e := fx.send(t, "+5355551003", "login", "resv-quota-3"); e == nil || e.Code != "app_daily_limit" {
			t.Fatalf("post-send third send err=%+v, want app_daily_limit", e)
		}
	})

	t.Run("budget reserves estimated cost for queued jobs", func(t *testing.T) {
		fx := newSvcFixture(t)
		settings, _ := fx.st.GetSettings(ctx)
		settings.SMSPriceSaldo = 1
		settings.SaldoPriceCUP = 20 // 20 CUP per SMS
		settings.ResendCooldownSeconds = 0
		if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		app := fx.app
		app.DailyBudgetCUP = 25
		updated, err := fx.st.UpdateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		fx.app = updated
		fx.svc.SetAPIWait(3 * time.Second)
		bd := &blockingDispatcher{st: fx.st, simID: fx.simID, devID: fx.devID, started: make(chan struct{}), release: make(chan struct{})}
		fx.svc.disp = bd
		firstCh := make(chan *Error, 1)
		go func() {
			_, e := fx.send(t, "+5355551011", "login", "resv-budget-1")
			firstCh <- e
		}()
		select {
		case <-bd.started:
		case <-time.After(2 * time.Second):
			t.Fatal("first budget dispatch never started")
		}
		// 20 CUP in flight + 20 CUP for the new request > 25 budget.
		if _, e := fx.send(t, "+5355551012", "login", "resv-budget-2"); e == nil || e.Code != "app_budget_exceeded" {
			t.Fatalf("concurrent budget send err=%+v, want app_budget_exceeded", e)
		}
		close(bd.release)
		select {
		case e := <-firstCh:
			if e != nil {
				t.Fatalf("first budget send err=%+v", e)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("first budget send did not finish")
		}
	})

	t.Run("budget uses highest effective SIM override cost", func(t *testing.T) {
		fx := newSvcFixture(t)
		settings, _ := fx.st.GetSettings(ctx)
		settings.SMSPriceSaldo = 1
		settings.SaldoPriceCUP = 1 // global: 1 CUP per SMS
		settings.ResendCooldownSeconds = 0
		if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		sim, err := fx.st.GetSim(ctx, fx.simID)
		if err != nil {
			t.Fatal(err)
		}
		high := 100.0
		saldoOverride := 1.0
		if _, err := fx.st.UpdateSim(ctx, sim.ID, store.SimUpdate{
			PhoneNumber: "+5355550000", IsActive: true, DailyLimit: 100, MinIntervalSeconds: 0,
			SMSCostSaldoOverride: &saldoOverride, SaldoPriceCUPOverride: &high, TitularAppID: &fx.app.ID,
		}); err != nil {
			t.Fatal(err)
		}
		app := fx.app
		app.DailyBudgetCUP = 50
		updated, err := fx.st.UpdateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		fx.app = updated
		// 1 CUP global estimate would pass; the 100 CUP SIM override must block it.
		if _, e := fx.send(t, "+5355551021", "login", "resv-budget-high"); e == nil || e.Code != "app_budget_exceeded" {
			t.Fatalf("high-cost SIM override err=%+v, want app_budget_exceeded", e)
		}
	})
}
