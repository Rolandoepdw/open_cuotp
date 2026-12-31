package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
	"github.com/gorilla/websocket"
)

type poolFixture struct {
	t      *testing.T
	st     *store.Store
	m      *Manager
	srv    *httptest.Server
	app    store.App
	secret []byte
}

func newPoolFixture(t *testing.T) *poolFixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	settings, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.ResendCooldownSeconds = 0
	settings.MaxOTPPerRecipientPerDay = 100
	if _, err := st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	app, _, err := st.CreateApp(ctx, "KHouse")
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st)
	m.SetTimings(400*time.Millisecond, 2*time.Second, 5*time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.URL.Query().Get("device"), 10, 64)
		dev, err := st.GetDevice(r.Context(), id)
		if err != nil {
			http.Error(w, "device not found", http.StatusNotFound)
			return
		}
		m.ServeWS(w, r, dev)
	}))
	t.Cleanup(srv.Close)
	return &poolFixture{t: t, st: st, m: m, srv: srv, app: app, secret: []byte("pool-test-secret-0123456789abcd")}
}

func (fx *poolFixture) addDevice(name, phone string, titular *int64) (store.Device, store.Sim) {
	fx.t.Helper()
	ctx := context.Background()
	dev, err := fx.st.CreateDevice(ctx, name)
	if err != nil {
		fx.t.Fatal(err)
	}
	if err := fx.st.ApplyTelemetry(ctx, dev.ID, store.Telemetry{Sims: []store.SimReport{{Slot: 0, Present: true, Carrier: "CUBACEL", SignalLevel: 3}}}); err != nil {
		fx.t.Fatal(err)
	}
	sims, _ := fx.st.ListSimsByDevice(ctx, dev.ID)
	sim, err := fx.st.UpdateSim(ctx, sims[0].ID, store.SimUpdate{
		PhoneNumber: phone, IsActive: true, DailyLimit: 20, MinIntervalSeconds: 0, TitularAppID: titular,
	})
	if err != nil {
		fx.t.Fatal(err)
	}
	if _, err := fx.st.SetDeviceStatus(ctx, dev.ID, "active"); err != nil {
		fx.t.Fatal(err)
	}
	dev, _ = fx.st.GetDevice(ctx, dev.ID)
	return dev, sim
}

func (fx *poolFixture) createJob(phone string) (otpID, jobID string) {
	fx.t.Helper()
	ctx := context.Background()
	otpID = otp.NewID("otp")
	jobID = otp.NewID("job")
	cipher, err := otp.SealCode(fx.secret, otpID, "123456")
	if err != nil {
		fx.t.Fatal(err)
	}
	req := &store.OTPRequest{
		ID: otpID, AppID: fx.app.ID, Phone: phone, Purpose: "login", IdempotencyKey: otpID,
		RequestHash: "h", CodeDigits: 6, CodeHash: otp.HashCode(fx.secret, otpID, "123456"),
		CodeCiphertext: &cipher, MaxAttempts: 5, Status: "pending",
		ExpiresAt: time.Now().Add(2 * time.Minute).UnixMilli(),
	}
	job := &store.SMSJob{ID: jobID, OTPRequestID: otpID, AppID: fx.app.ID, Recipient: phone, Status: "queued"}
	if err := fx.st.InsertOTPAndJob(ctx, req, job); err != nil {
		fx.t.Fatal(err)
	}
	return otpID, jobID
}

func (fx *poolFixture) dispatch(jobID, phone string) <-chan Outcome {
	return fx.m.Dispatch(DispatchRequest{
		JobID: jobID, AppID: fx.app.ID, Recipient: phone,
		Body: "KHouse: tu codigo es 123456. Vence en 5 min.", ExpiresAt: time.Now().Add(2 * time.Minute).UnixMilli(),
	})
}

func (fx *poolFixture) wsURL(deviceID int64) string {
	return "ws" + strings.TrimPrefix(fx.srv.URL, "http") + fmt.Sprintf("/ws?device=%d", deviceID)
}

type testWorker struct {
	t        *testing.T
	conn     *websocket.Conn
	deviceID int64
}

func (fx *poolFixture) connect(deviceID int64) *testWorker {
	fx.t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(fx.wsURL(deviceID), nil)
	if err != nil {
		fx.t.Fatalf("dial worker: %v", err)
	}
	w := &testWorker{t: fx.t, conn: conn, deviceID: deviceID}
	fx.t.Cleanup(func() { _ = conn.Close() })
	wel := w.read(2 * time.Second)
	expectType(fx.t, wel, TypeWelcome)
	return w
}

func (w *testWorker) read(timeout time.Duration) map[string]any {
	w.t.Helper()
	if err := w.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		w.t.Fatal(err)
	}
	_, data, err := w.conn.ReadMessage()
	if err != nil {
		w.t.Fatalf("worker %d read: %v", w.deviceID, err)
	}
	var msg map[string]any
	if err := json.Unmarshal(data, &msg); err != nil {
		w.t.Fatalf("worker %d json: %v (%s)", w.deviceID, err, data)
	}
	return msg
}

func (w *testWorker) tryRead(timeout time.Duration) (map[string]any, error) {
	_ = w.conn.SetReadDeadline(time.Now().Add(timeout))
	_, data, err := w.conn.ReadMessage()
	if err != nil {
		return nil, err
	}
	var msg map[string]any
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func (w *testWorker) send(v any) {
	w.t.Helper()
	if err := w.conn.WriteJSON(v); err != nil {
		w.t.Fatalf("worker %d write: %v", w.deviceID, err)
	}
}

func (w *testWorker) hello() {
	w.t.Helper()
	w.send(map[string]any{
		"type": TypeHello, "app_version": "1.0.0", "android_version": "15", "model": "Redmi 15",
		"battery_level": 77, "is_charging": true,
		"sims": []any{
			map[string]any{"slot": 0, "present": true, "carrier": "CUBACEL", "signal_level": 3},
			map[string]any{"slot": 1, "present": false, "carrier": "", "signal_level": 0},
		},
	})
	expectType(w.t, w.read(2*time.Second), TypeConfig)
}

func expectType(t *testing.T, msg map[string]any, typ string) {
	t.Helper()
	if msg["type"] != typ {
		t.Fatalf("message type = %v, want %s (msg=%v)", msg["type"], typ, msg)
	}
}

func awaitOutcome(t *testing.T, ch <-chan Outcome) Outcome {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for dispatch outcome")
		return Outcome{}
	}
}

func acceptSend(t *testing.T, w *testWorker, offer map[string]any) {
	t.Helper()
	jobID, _ := offer["job_id"].(string)
	attemptID, _ := offer["attempt_id"].(string)
	w.send(map[string]any{"type": TypeJobAccept, "job_id": jobID, "attempt_id": attemptID})
	commit := w.read(2 * time.Second)
	expectType(t, commit, TypeJobCommit)
	if commit["attempt_id"] != attemptID {
		t.Fatalf("commit attempt = %v want %s", commit["attempt_id"], attemptID)
	}
	w.send(map[string]any{"type": TypeJobStarted, "job_id": jobID, "attempt_id": attemptID})
	w.send(map[string]any{"type": TypeJobSent, "job_id": jobID, "attempt_id": attemptID, "result_code": 0})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestDispatchHappyPathTelemetryAndDelivery(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev, sim := fx.addDevice("Redmi 15", "+5355550101", &fx.app.ID)
	w := fx.connect(dev.ID)
	w.hello()
	// Telemetry from hello is persisted and config exposes the SIMs.
	d, _ := fx.st.GetDevice(ctx, dev.ID)
	if d.BatteryLevel == nil || *d.BatteryLevel != 77 || d.IsCharging == nil || !*d.IsCharging || d.Model != "Redmi 15" {
		t.Fatalf("device telemetry: %+v", d)
	}
	sims, _ := fx.st.ListSimsByDevice(ctx, dev.ID)
	if len(sims) != 2 || sims[0].SignalLevel != 3 || sims[0].Carrier != "CUBACEL" || !sims[0].IsPresent {
		t.Fatalf("hello sims: %+v", sims)
	}
	// Heartbeat gets an ack and updates last seen.
	before := time.Now().Add(-time.Second).UnixMilli()
	w.send(map[string]any{"type": TypeHeartbeat, "battery_level": 76, "is_charging": true})
	expectType(t, w.read(2*time.Second), TypeHeartbeatAck)
	d, _ = fx.st.GetDevice(ctx, dev.ID)
	if d.LastSeenAt == nil || *d.LastSeenAt < before || d.BatteryLevel == nil || *d.BatteryLevel != 76 {
		t.Fatalf("heartbeat telemetry: %+v", d)
	}

	otpID, jobID := fx.createJob("+5355550101")
	ch := fx.dispatch(jobID, "+5355550101")
	offer := w.read(2 * time.Second)
	expectType(t, offer, TypeJobOffer)
	if offer["job_id"] != jobID || offer["phone"] != "+5355550101" || offer["body"] != "KHouse: tu codigo es 123456. Vence en 5 min." ||
		offer["slot"].(float64) != 0 || int64(offer["sim_id"].(float64)) != sim.ID {
		t.Fatalf("unexpected offer: %v", offer)
	}
	acceptSend(t, w, offer)
	out := awaitOutcome(t, ch)
	if out.Status != OutcomeSent {
		t.Fatalf("outcome = %+v", out)
	}
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.Status != "sent" || job.SimID == nil || *job.SimID != sim.ID || job.DeviceID == nil || *job.DeviceID != dev.ID ||
		job.CostSaldo == nil || *job.CostSaldo != 1 || job.CostCUP == nil || *job.CostCUP != 1 || job.IsFallback {
		t.Fatalf("job after sent: %+v", job)
	}
	if job.SentAt == nil {
		t.Fatal("sent_at missing")
	}
	o, _ := fx.st.GetOTPRequest(ctx, otpID)
	if o.CodeCiphertext != nil {
		t.Fatal("ciphertext not cleared after send")
	}
	attempts, _ := fx.st.ListAttemptsByJob(ctx, jobID)
	if len(attempts) != 1 || attempts[0].Status != "sent" || attempts[0].SentResultCode == nil || *attempts[0].SentResultCode != 0 {
		t.Fatalf("attempts after send: %+v", attempts)
	}

	// Delivery receipt arrives later on the same socket.
	w.send(map[string]any{"type": TypeJobDelivered, "job_id": jobID, "attempt_id": attempts[0].ID, "receipt_code": 0})
	waitFor(t, "job delivered", func() bool {
		j, _ := fx.st.GetJob(ctx, jobID)
		return j.Status == "delivered" && j.DeliveredAt != nil
	})
	attempts, _ = fx.st.ListAttemptsByJob(ctx, jobID)
	if attempts[0].DeliveryResultCode == nil || *attempts[0].DeliveryResultCode != 0 {
		t.Fatalf("delivery code not stored: %+v", attempts[0])
	}

	// Delivery failure on a second job transitions to failed with cost kept.
	_, jobID2 := fx.createJob("+5355550102")
	ch2 := fx.dispatch(jobID2, "+5355550102")
	offer2 := w.read(2 * time.Second)
	expectType(t, offer2, TypeJobOffer)
	// SIM min interval is 0, so the same SIM is offered again immediately.
	acceptSend(t, w, offer2)
	if out := awaitOutcome(t, ch2); out.Status != OutcomeSent {
		t.Fatalf("second outcome = %+v", out)
	}
	att2, _ := fx.st.ListAttemptsByJob(ctx, jobID2)
	w.send(map[string]any{"type": TypeJobDeliveryFailed, "job_id": jobID2, "attempt_id": att2[0].ID, "receipt_code": 64})
	waitFor(t, "job delivery failed", func() bool {
		j, _ := fx.st.GetJob(ctx, jobID2)
		return j.Status == "failed" && j.FailureStage != nil && *j.FailureStage == "delivery"
	})
	j2, _ := fx.st.GetJob(ctx, jobID2)
	if j2.SentAt == nil || j2.CostCUP == nil {
		t.Fatalf("delivery failure lost sent/cost: %+v", j2)
	}
}

func TestDispatchFailoverOnRejectWithFallback(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev1, sim1 := fx.addDevice("Titular", "+5355550201", &fx.app.ID)
	dev2, sim2 := fx.addDevice("Pool", "+5355550202", nil)
	w1 := fx.connect(dev1.ID)
	w1.hello()
	w2 := fx.connect(dev2.ID)
	w2.hello()

	_, jobID := fx.createJob("+5355550200")
	ch := fx.dispatch(jobID, "+5355550200")
	offer1 := w1.read(2 * time.Second)
	expectType(t, offer1, TypeJobOffer)
	if int64(offer1["sim_id"].(float64)) != sim1.ID {
		t.Fatalf("first offer went to sim %v, want titular %d", offer1["sim_id"], sim1.ID)
	}
	w1.send(map[string]any{"type": TypeJobReject, "job_id": jobID, "attempt_id": offer1["attempt_id"], "reason": "no_sim"})

	offer2 := w2.read(2 * time.Second)
	expectType(t, offer2, TypeJobOffer)
	if int64(offer2["sim_id"].(float64)) != sim2.ID {
		t.Fatalf("fallback offer went to sim %v, want %d", offer2["sim_id"], sim2.ID)
	}
	acceptSend(t, w2, offer2)
	out := awaitOutcome(t, ch)
	if out.Status != OutcomeSent {
		t.Fatalf("outcome = %+v", out)
	}
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.SimID == nil || *job.SimID != sim2.ID || job.DeviceID == nil || *job.DeviceID != dev2.ID || !job.IsFallback {
		t.Fatalf("job fallback: %+v", job)
	}
	attempts, _ := fx.st.ListAttemptsByJob(ctx, jobID)
	if len(attempts) != 2 || attempts[0].Status != "failed" || attempts[0].ErrorCode == nil || *attempts[0].ErrorCode != "no_sim" ||
		attempts[0].SimID != sim1.ID || attempts[1].Status != "sent" || attempts[1].SimID != sim2.ID {
		t.Fatalf("attempts: %+v", attempts)
	}
}

func TestDispatchAcceptTimeoutFailover(t *testing.T) {
	fx := newPoolFixture(t)
	fx.m.SetTimings(120*time.Millisecond, time.Second, 3*time.Second)
	dev1, sim1 := fx.addDevice("Titular", "+5355550301", &fx.app.ID)
	dev2, sim2 := fx.addDevice("Pool", "+5355550302", nil)
	w1 := fx.connect(dev1.ID)
	w1.hello()
	w2 := fx.connect(dev2.ID)
	w2.hello()

	_, jobID := fx.createJob("+5355550300")
	ch := fx.dispatch(jobID, "+5355550300")
	offer1 := w1.read(2 * time.Second)
	expectType(t, offer1, TypeJobOffer)
	// Worker 1 never answers; manager must fail over after accept timeout.
	offer2 := w2.read(2 * time.Second)
	expectType(t, offer2, TypeJobOffer)
	if int64(offer2["sim_id"].(float64)) != sim2.ID {
		t.Fatalf("fallback sim = %v, want %d", offer2["sim_id"], sim2.ID)
	}
	acceptSend(t, w2, offer2)
	out := awaitOutcome(t, ch)
	if out.Status != OutcomeSent {
		t.Fatalf("outcome = %+v", out)
	}
	attempts, _ := fx.st.ListAttemptsByJob(context.Background(), jobID)
	if len(attempts) != 2 || attempts[0].ErrorCode == nil || *attempts[0].ErrorCode != "accept_timeout" || attempts[0].SimID != sim1.ID {
		t.Fatalf("attempts: %+v", attempts)
	}
}

func TestDispatchAmbiguousAfterCommitIsNotReassigned(t *testing.T) {
	fx := newPoolFixture(t)
	fx.m.SetTimings(time.Second, 150*time.Millisecond, 2*time.Second)
	ctx := context.Background()
	dev1, _ := fx.addDevice("Titular", "+5355550401", &fx.app.ID)
	dev2, sim2 := fx.addDevice("Pool", "+5355550402", nil)
	w1 := fx.connect(dev1.ID)
	w1.hello()
	w2 := fx.connect(dev2.ID)
	w2.hello()

	otpID, jobID := fx.createJob("+5355550400")
	ch := fx.dispatch(jobID, "+5355550400")
	offer := w1.read(2 * time.Second)
	expectType(t, offer, TypeJobOffer)
	attemptID := offer["attempt_id"].(string)
	w1.send(map[string]any{"type": TypeJobAccept, "job_id": jobID, "attempt_id": attemptID})
	expectType(t, w1.read(2*time.Second), TypeJobCommit)
	w1.send(map[string]any{"type": TypeJobStarted, "job_id": jobID, "attempt_id": attemptID})
	// Worker 1 goes silent after receiving commit: ambiguous result.
	out := awaitOutcome(t, ch)
	if out.Status != OutcomePending {
		t.Fatalf("ambiguous outcome = %+v, want pending", out)
	}
	// Worker 2 must not receive an offer (no blind reassign after commit).
	if msg, err := w2.tryRead(150 * time.Millisecond); err == nil {
		t.Fatalf("worker2 should not receive a message after ambiguous commit, got %v", msg)
	}
	_ = sim2
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.Status != "queued" {
		t.Fatalf("ambiguous job status = %s, want queued", job.Status)
	}
	// Late SENT from worker 1 is reconciled by the unsolicited handler.
	w1.send(map[string]any{"type": TypeJobSent, "job_id": jobID, "attempt_id": attemptID, "result_code": 0})
	waitFor(t, "late sent reconciled", func() bool {
		j, _ := fx.st.GetJob(ctx, jobID)
		return j.Status == "sent" && j.SentAt != nil && j.CostCUP != nil && *j.CostCUP == 1
	})
	o, _ := fx.st.GetOTPRequest(ctx, otpID)
	if o.CodeCiphertext != nil {
		t.Fatal("ciphertext not cleared on late sent")
	}
}

func TestDispatchDisconnectDuringOfferFailsOver(t *testing.T) {
	fx := newPoolFixture(t)
	dev1, _ := fx.addDevice("Titular", "+5355550501", &fx.app.ID)
	dev2, sim2 := fx.addDevice("Pool", "+5355550502", nil)
	w1 := fx.connect(dev1.ID)
	w1.hello()
	w2 := fx.connect(dev2.ID)
	w2.hello()

	_, jobID := fx.createJob("+5355550500")
	ch := fx.dispatch(jobID, "+5355550500")
	offer1 := w1.read(2 * time.Second)
	expectType(t, offer1, TypeJobOffer)
	_ = w1.conn.Close() // drop before accepting
	offer2 := w2.read(2 * time.Second)
	expectType(t, offer2, TypeJobOffer)
	if int64(offer2["sim_id"].(float64)) != sim2.ID {
		t.Fatalf("fallback sim = %v, want %d", offer2["sim_id"], sim2.ID)
	}
	acceptSend(t, w2, offer2)
	out := awaitOutcome(t, ch)
	if out.Status != OutcomeSent {
		t.Fatalf("outcome = %+v", out)
	}
	attempts, _ := fx.st.ListAttemptsByJob(context.Background(), jobID)
	if len(attempts) != 2 || attempts[0].ErrorCode == nil || *attempts[0].ErrorCode != "device_disconnected" {
		t.Fatalf("attempts: %+v", attempts)
	}
}

func (fx *poolFixture) pick(appID int64, excluded map[int64]bool) *candidate {
	fx.t.Helper()
	settings, err := fx.st.GetSettings(context.Background())
	if err != nil {
		fx.t.Fatal(err)
	}
	fx.m.mu.Lock()
	defer fx.m.mu.Unlock()
	c, err := fx.m.pickCandidate(context.Background(), appID, settings, excluded)
	if err != nil {
		fx.t.Fatal(err)
	}
	return c
}

func TestSelectionTiersQuotaAndCrossAppSetting(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	other, _, err := fx.st.CreateApp(ctx, "OtherApp")
	if err != nil {
		t.Fatal(err)
	}
	dev1, sim1 := fx.addDevice("TitularA", "+5355550601", &fx.app.ID)
	dev2, sim2 := fx.addDevice("Shared1", "+5355550602", nil)
	dev3, sim3 := fx.addDevice("TitularB", "+5355550603", &other.ID)
	dev4, sim4 := fx.addDevice("Shared2", "+5355550604", nil)
	// Keep sockets alive for Online checks.
	w1 := fx.connect(dev1.ID)
	w1.hello()
	w2 := fx.connect(dev2.ID)
	w2.hello()
	w3 := fx.connect(dev3.ID)
	w3.hello()
	w4 := fx.connect(dev4.ID)
	w4.hello()
	_ = w1
	_ = w2
	_ = w3
	_ = w4

	if c := fx.pick(fx.app.ID, nil); c == nil || c.sim.ID != sim1.ID {
		t.Fatalf("tier 0 expected sim %d, got %+v", sim1.ID, c)
	}
	// Record one sent job on sim1 today with limit 1 → sim1 exhausted, moves to shared pool.
	sim1Limit := 1
	upd, err := fx.st.UpdateSim(ctx, sim1.ID, store.SimUpdate{PhoneNumber: "+5355550601", IsActive: true, DailyLimit: sim1Limit, MinIntervalSeconds: 0, TitularAppID: &fx.app.ID})
	if err != nil {
		t.Fatal(err)
	}
	listSims := func() []store.Sim { s, _ := fx.st.ListAllSims(ctx); return s }
	_ = listSims
	// Insert a sent job on the same app using sim1 via store (does not need pool).
	_, oldJob := fx.createJob("+5355550699")
	if _, err := fx.st.MarkJobSent(ctx, oldJob, upd.ID, dev1.ID, false, 1, 1, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// Both shared SIMs have sent=0; tie breaks by sim id → sim2.
	if c := fx.pick(fx.app.ID, nil); c == nil || c.sim.ID != sim2.ID {
		t.Fatalf("tier 1 expected sim %d, got %+v", sim2.ID, c)
	}
	// Give sim2 one sent job; shared sim4 (sent=0) then wins on utilization.
	_, oldJob2 := fx.createJob("+5355550698")
	if _, err := fx.st.MarkJobSent(ctx, oldJob2, sim2.ID, dev2.ID, false, 1, 1, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if c := fx.pick(fx.app.ID, nil); c == nil || c.sim.ID != sim4.ID {
		t.Fatalf("utilization tiebreak expected sim %d, got %+v", sim4.ID, c)
	}
	// Exclude shared pool → tier 2 (other app's titular) allowed by default.
	if c := fx.pick(fx.app.ID, map[int64]bool{sim2.ID: true, sim4.ID: true}); c == nil || c.sim.ID != sim3.ID {
		t.Fatalf("tier 2 expected sim %d, got %+v", sim3.ID, c)
	}
	// Turn cross-app fallback off → no candidate.
	settings, _ := fx.st.GetSettings(ctx)
	settings.AllowCrossAppFallback = false
	if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if c := fx.pick(fx.app.ID, map[int64]bool{sim2.ID: true, sim4.ID: true}); c != nil {
		t.Fatalf("cross-app fallback disabled, expected nil, got %+v", c)
	}
}

func TestDispatchFailsWhenSendingDisabled(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev, _ := fx.addDevice("Titular", "+5355550801", &fx.app.ID)
	w := fx.connect(dev.ID)
	w.hello()
	_, jobID := fx.createJob("+5355550800")
	settings, err := fx.st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.SendingEnabled = false
	if _, err := fx.st.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	ch := fx.dispatch(jobID, "+5355550800")
	out := awaitOutcome(t, ch)
	if out.Status != OutcomeFailed || out.FailureCode != "sending_disabled" {
		t.Fatalf("outcome=%+v, want failed sending_disabled", out)
	}
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.Status != "failed" || job.FailureCode == nil || *job.FailureCode != "sending_disabled" {
		t.Fatalf("job=%+v", job)
	}
	attempts, _ := fx.st.ListAttemptsByJob(ctx, jobID)
	if len(attempts) != 0 {
		t.Fatalf("kill switch should prevent offering, got attempts=%+v", attempts)
	}
}

func TestDrainBufferedSentEventMarksJobSent(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev, sim := fx.addDevice("Titular", "+5355550901", &fx.app.ID)
	otpID, jobID := fx.createJob("+5355550900")
	attempt := &store.SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := fx.st.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	ch := make(chan workerMsg, 4)
	zero := 0
	ch <- workerMsg{Type: TypeJobStarted, JobID: jobID, AttemptID: attempt.ID}
	ch <- workerMsg{Type: TypeJobSent, JobID: jobID, AttemptID: attempt.ID, ResultCode: &zero}
	sent, failCode := fx.m.drainBufferedEvents(dev.ID, ch)
	if !sent || failCode != "" {
		t.Fatalf("drain sent=%v failCode=%q, want true and empty", sent, failCode)
	}
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.Status != "sent" || job.SentAt == nil || job.CostCUP == nil || *job.CostCUP != 1 {
		t.Fatalf("job after drained sent: %+v", job)
	}
	o, _ := fx.st.GetOTPRequest(ctx, otpID)
	if o.CodeCiphertext != nil {
		t.Fatal("ciphertext not cleared after drained sent")
	}
}

func TestMarkSentReconcilesEarlyDeliveryReceipt(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev, sim := fx.addDevice("Titular", "+5355551001", &fx.app.ID)
	otpID, jobID := fx.createJob("+5355551000")
	attempt := &store.SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := fx.st.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetAttemptDeliveryResult(ctx, attempt.ID, -1); err != nil {
		t.Fatal(err)
	}
	if err := fx.m.markSent(ctx, attempt.ID, -1); err != nil {
		t.Fatal(err)
	}
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.Status != "delivered" || job.DeliveredAt == nil || job.SentAt == nil ||
		job.CostCUP == nil || *job.CostCUP != 1 || job.CostSaldo == nil || *job.CostSaldo != 1 {
		t.Fatalf("job after early delivery reconcile: %+v", job)
	}
	o, _ := fx.st.GetOTPRequest(ctx, otpID)
	if o.CodeCiphertext != nil {
		t.Fatal("ciphertext not cleared after sent+delivered")
	}
}

func TestMarkSentReconcilesEarlyDeliveryFailure(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev, sim := fx.addDevice("Titular", "+5355551101", &fx.app.ID)
	_, jobID := fx.createJob("+5355551100")
	attempt := &store.SMSAttempt{JobID: jobID, SimID: sim.ID, DeviceID: dev.ID}
	if err := fx.st.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetAttemptDeliveryResult(ctx, attempt.ID, 64); err != nil {
		t.Fatal(err)
	}
	if err := fx.m.markSent(ctx, attempt.ID, -1); err != nil {
		t.Fatal(err)
	}
	job, _ := fx.st.GetJob(ctx, jobID)
	if job.Status != "failed" || job.FailureStage == nil || *job.FailureStage != "delivery" ||
		job.FailureCode == nil || *job.FailureCode != "delivery_failed_64" ||
		job.SentAt == nil || job.CostCUP == nil || *job.CostCUP != 1 {
		t.Fatalf("job after early delivery failure: %+v", job)
	}
}

func TestAuditAmbiguousAttemptKeepsReservationAndReconcilesLateSent(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	fx.m.SetTimings(400*time.Millisecond, 250*time.Millisecond, 5*time.Second)
	dev, sim := fx.addDevice("Titular", "+5355559001", &fx.app.ID)
	sim, err := fx.st.UpdateSim(ctx, sim.ID, store.SimUpdate{
		PhoneNumber: "+5355559001", IsActive: true, DailyLimit: 1, MinIntervalSeconds: 0, TitularAppID: &fx.app.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := fx.connect(dev.ID)
	w.hello()

	_, job1 := fx.createJob("+5355559000")
	ch1 := fx.dispatch(job1, "+5355559000")
	offer := w.read(2 * time.Second)
	expectType(t, offer, TypeJobOffer)
	attemptID := offer["attempt_id"].(string)
	w.send(map[string]any{"type": TypeJobAccept, "job_id": job1, "attempt_id": attemptID})
	expectType(t, w.read(2*time.Second), TypeJobCommit)
	w.send(map[string]any{"type": TypeJobStarted, "job_id": job1, "attempt_id": attemptID})
	if out := awaitOutcome(t, ch1); out.Status != OutcomePending {
		t.Fatalf("ambiguous outcome = %+v, want pending", out)
	}
	// Reservation must still be held in SQLite for the queued ambiguous job.
	res, _ := fx.st.AttemptReservations(ctx)
	if res.OpenBySim[sim.ID] != 1 || res.OpenByDevice[dev.ID] != 1 {
		t.Fatalf("reservations after ambiguous: %+v", res)
	}
	// Second dispatch must find no candidate (daily_limit=1, max_inflight=1)
	// instead of offering another SMS on the same SIM.
	_, job2 := fx.createJob("+5355559005")
	ch2 := fx.dispatch(job2, "+5355559005")
	if out := awaitOutcome(t, ch2); out.Status != OutcomeFailed || out.FailureCode != "no_device" {
		t.Fatalf("second dispatch = %+v, want failed no_device", out)
	}
	j2, _ := fx.st.GetJob(ctx, job2)
	if j2.Status != "failed" || j2.FailureCode == nil || *j2.FailureCode != "no_device" {
		t.Fatalf("second job = %+v", j2)
	}
	// Late SENT reconciles the first job and releases the reservation.
	w.send(map[string]any{"type": TypeJobSent, "job_id": job1, "attempt_id": attemptID, "result_code": -1})
	waitFor(t, "first job sent after late SENT", func() bool {
		j, _ := fx.st.GetJob(ctx, job1)
		return j.Status == "sent"
	})
	j1, _ := fx.st.GetJob(ctx, job1)
	if j1.CostCUP == nil || j1.SimID == nil || *j1.SimID != sim.ID {
		t.Fatalf("late-reconciled job = %+v", j1)
	}
	res, _ = fx.st.AttemptReservations(ctx)
	if res.OpenBySim[sim.ID] != 0 {
		t.Fatalf("reservation not released after late SENT: %+v", res)
	}
	usage, _ := fx.st.SimUsageForRange(ctx, 0, time.Now().Add(24*time.Hour).UnixMilli())
	if usage[sim.ID].Sent != 1 {
		t.Fatalf("daily limit exceeded: sent=%d want 1", usage[sim.ID].Sent)
	}
}

func TestAuditPostCommitFailureDoesNotFailover(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	dev1, sim1 := fx.addDevice("Titular", "+5355559101", &fx.app.ID)
	dev2, _ := fx.addDevice("Pool", "+5355559102", nil)
	w1 := fx.connect(dev1.ID)
	w1.hello()
	w2 := fx.connect(dev2.ID)
	w2.hello()

	_, jobID := fx.createJob("+5355559100")
	ch := fx.dispatch(jobID, "+5355559100")
	offer := w1.read(2 * time.Second)
	expectType(t, offer, TypeJobOffer)
	attemptID := offer["attempt_id"].(string)
	w1.send(map[string]any{"type": TypeJobAccept, "job_id": jobID, "attempt_id": attemptID})
	expectType(t, w1.read(2*time.Second), TypeJobCommit)
	w1.send(map[string]any{"type": TypeJobFailed, "job_id": jobID, "attempt_id": attemptID, "reason": "sent_result_1"})
	if out := awaitOutcome(t, ch); out.Status != OutcomeFailed || out.FailureCode != "sent_result_1" {
		t.Fatalf("post-commit failure outcome = %+v, want failed sent_result_1", out)
	}
	j, _ := fx.st.GetJob(ctx, jobID)
	if j.Status != "failed" || j.FailureStage == nil || *j.FailureStage != "dispatch" || *j.FailureCode != "sent_result_1" {
		t.Fatalf("job after post-commit failure: %+v", j)
	}
	attempts, _ := fx.st.ListAttemptsByJob(ctx, jobID)
	if len(attempts) != 1 || attempts[0].SimID != sim1.ID {
		t.Fatalf("must not fail over after commit: attempts=%+v", attempts)
	}
	if msg, err := w2.tryRead(150 * time.Millisecond); err == nil {
		t.Fatalf("second SIM received unexpected message after post-commit failure: %v", msg)
	}
	res, _ := fx.st.AttemptReservations(ctx)
	if res.OpenBySim[sim1.ID] != 0 || res.OpenByDevice[dev1.ID] != 0 {
		t.Fatalf("failed attempt still reserved: %+v", res)
	}
}

func TestAuditInterruptedFailureIsAmbiguous(t *testing.T) {
	fx := newPoolFixture(t)
	ctx := context.Background()
	fx.m.SetTimings(400*time.Millisecond, 2*time.Second, 5*time.Second)
	dev, _ := fx.addDevice("Titular", "+5355559201", &fx.app.ID)
	w := fx.connect(dev.ID)
	w.hello()
	_, jobID := fx.createJob("+5355559200")
	ch := fx.dispatch(jobID, "+5355559200")
	offer := w.read(2 * time.Second)
	attemptID := offer["attempt_id"].(string)
	w.send(map[string]any{"type": TypeJobAccept, "job_id": jobID, "attempt_id": attemptID})
	expectType(t, w.read(2*time.Second), TypeJobCommit)
	w.send(map[string]any{"type": TypeJobFailed, "job_id": jobID, "attempt_id": attemptID, "reason": "interrupted"})
	if out := awaitOutcome(t, ch); out.Status != OutcomePending {
		t.Fatalf("interrupted outcome = %+v, want pending", out)
	}
	j, _ := fx.st.GetJob(ctx, jobID)
	a, _ := fx.st.GetAttempt(ctx, attemptID)
	if j.Status != "queued" || a.Status != "committed" {
		t.Fatalf("interrupted must stay ambiguous: job=%s attempt=%s", j.Status, a.Status)
	}
	// A late SENT still reconciles.
	w.send(map[string]any{"type": TypeJobSent, "job_id": jobID, "attempt_id": attemptID, "result_code": -1})
	waitFor(t, "job sent after interrupted + late SENT", func() bool {
		cur, _ := fx.st.GetJob(ctx, jobID)
		return cur.Status == "sent"
	})
}

func TestAuditRouteWaiterReturnsFalseWhenClosedOrFull(t *testing.T) {
	fx := newPoolFixture(t)
	ch := fx.m.addWaiter("att_x", 7)
	// Fill the channel (capacity 8).
	for i := 0; i < cap(ch); i++ {
		if !fx.m.routeWaiter(7, "att_x", workerMsg{Type: TypeJobStarted, AttemptID: "att_x"}) {
			t.Fatalf("route %d should succeed", i)
		}
	}
	if fx.m.routeWaiter(7, "att_x", workerMsg{Type: TypeJobStarted, AttemptID: "att_x"}) {
		t.Fatal("full waiter channel must return false so caller uses handleUnrouted")
	}
	fx.m.removeWaiter("att_x")
	if fx.m.routeWaiter(7, "att_x", workerMsg{Type: TypeJobStarted, AttemptID: "att_x"}) {
		t.Fatal("removed waiter must return false")
	}
}

func TestStaleWorkersGoOffline(t *testing.T) {
	fx := newPoolFixture(t)
	dev, _ := fx.addDevice("Redmi 8", "+5355550701", &fx.app.ID)
	w := fx.connect(dev.ID)
	w.hello()
	if !fx.m.Hub().Online(dev.ID) {
		t.Fatal("worker should be online")
	}
	time.Sleep(80 * time.Millisecond)
	fx.m.hub.closeStale(fx.m.now().UnixMilli(), 50*time.Millisecond)
	waitFor(t, "worker offline", func() bool { return !fx.m.Hub().Online(dev.ID) })
}
