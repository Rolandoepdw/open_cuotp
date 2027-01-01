// Package pool manages Android workers, SIM selection, job dispatch and
// failover over persistent WebSockets.
package pool

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

type waiter struct {
	ch       chan workerMsg
	deviceID int64
}

// Manager owns worker sockets, reservations and dispatch.
type Manager struct {
	st  *store.Store
	hub *Hub
	now func() time.Time

	mu sync.Mutex // serializes candidate selection + attempt creation

	waitersMu sync.RWMutex
	waiters   map[string]*waiter

	acceptTimeout   time.Duration
	resultTimeout   time.Duration
	dispatchMax     time.Duration
	offlineAfter    time.Duration
	staleCheckEvery time.Duration
	expireEvery     time.Duration
	purgeEvery      time.Duration
	retentionDays   int
}

// NewManager creates a pool manager with production timing defaults.
func NewManager(st *store.Store) *Manager {
	m := &Manager{
		st:              st,
		now:             time.Now,
		waiters:         map[string]*waiter{},
		acceptTimeout:   DefaultAcceptTimeout,
		resultTimeout:   DefaultResultTimeout,
		dispatchMax:     DefaultDispatchMax,
		offlineAfter:    DefaultOfflineAfter,
		staleCheckEvery: defaultStaleCheckEvery,
		expireEvery:     defaultExpireEvery,
		purgeEvery:      6 * time.Hour,
		retentionDays:   90,
	}
	m.hub = newHub(m)
	return m
}

// SetTimings overrides dispatch timeouts (used by tests and tuning).
func (m *Manager) SetTimings(acceptTimeout, resultTimeout, dispatchMax time.Duration) {
	m.acceptTimeout = acceptTimeout
	m.resultTimeout = resultTimeout
	m.dispatchMax = dispatchMax
}

// SetRetentionDays configures automatic purge of terminal OTP history older
// than days (0 disables retention purge).
func (m *Manager) SetRetentionDays(days int) {
	if days < 0 {
		days = 0
	}
	m.retentionDays = days
}

func (m *Manager) purgeOldData(ctx context.Context) {
	nowMs := m.now().UnixMilli()
	if err := m.st.ClearExpiredPairingCodes(ctx, nowMs); err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("clear expired pairing codes failed", "err", err)
	}
	if m.retentionDays <= 0 {
		return
	}
	cutoff := m.now().Add(-time.Duration(m.retentionDays) * 24 * time.Hour).UnixMilli()
	n, err := m.st.PurgeOldOTPRequests(ctx, cutoff)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Warn("purge old otp data failed", "err", err)
		}
		return
	}
	if n > 0 {
		slog.Info("purged old otp data", "requests", n, "retention_days", m.retentionDays)
	}
}

// Hub returns the live connection registry.
func (m *Manager) Hub() *Hub { return m.hub }

// Run starts background housekeeping until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	// Jobs queued before a process restart lost their dispatch goroutine.
	// Reconcile verified ones, fail pre-commit orphans safely, and keep
	// committed/started jobs ambiguous for late receipts or expiry.
	if err := m.st.RecoverOrphanedQueuedJobs(ctx, m.now().UnixMilli()); err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("recover orphaned queued jobs failed", "err", err)
	}
	m.purgeOldData(ctx)
	staleTicker := time.NewTicker(m.staleCheckEvery)
	defer staleTicker.Stop()
	expireTicker := time.NewTicker(m.expireEvery)
	defer expireTicker.Stop()
	purgeTicker := time.NewTicker(m.purgeEvery)
	defer purgeTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-staleTicker.C:
			m.hub.closeStale(m.now().UnixMilli(), m.offlineAfter)
		case <-expireTicker.C:
			if err := m.st.ExpireStale(ctx, m.now().UnixMilli()); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("expire stale jobs failed", "err", err)
			}
		case <-purgeTicker.C:
			m.purgeOldData(ctx)
		}
	}
}

// DisconnectDevice closes the current worker socket for a device.
func (m *Manager) DisconnectDevice(deviceID int64) { m.hub.CloseDevice(deviceID) }

// ServeWS upgrades an authenticated device connection and starts its pumps.
func (m *Manager) ServeWS(w http.ResponseWriter, r *http.Request, device store.Device) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Warn("worker websocket upgrade failed", "device_id", device.ID, "err", err)
		return
	}
	nowMs := m.now().UnixMilli()
	c := &client{
		hub:      m.hub,
		deviceID: device.ID,
		conn:     conn,
		send:     make(chan []byte, 64),
		done:     make(chan struct{}),
	}
	c.lastSeen.Store(nowMs)
	if old := m.hub.register(c); old != nil {
		old.close()
	}
	go c.writePump()
	c.enqueue(welcomeMsg{
		Type:                     TypeWelcome,
		DeviceID:                 device.ID,
		HeartbeatIntervalSeconds: int(DefaultHeartbeatInterval / time.Second),
		OfflineAfterSeconds:      int(m.offlineAfter / time.Second),
		ServerTime:               nowMs,
	})
	slog.Info("worker connected", "device_id", device.ID, "name", device.Name)
	go c.readPump()
}

func (m *Manager) onDisconnect(deviceID int64) {
	slog.Info("worker disconnected", "device_id", deviceID)
	m.waitersMu.RLock()
	var targets []*waiter
	for _, w := range m.waiters {
		if w.deviceID == deviceID {
			targets = append(targets, w)
		}
	}
	m.waitersMu.RUnlock()
	for _, w := range targets {
		select {
		case w.ch <- workerMsg{Type: TypeDisconnected}:
		default:
		}
	}
}

func (m *Manager) addWaiter(attemptID string, deviceID int64) chan workerMsg {
	ch := make(chan workerMsg, 8)
	m.waitersMu.Lock()
	m.waiters[attemptID] = &waiter{ch: ch, deviceID: deviceID}
	m.waitersMu.Unlock()
	return ch
}

func (m *Manager) removeWaiter(attemptID string) {
	m.waitersMu.Lock()
	delete(m.waiters, attemptID)
	m.waitersMu.Unlock()
}

func (m *Manager) routeWaiter(deviceID int64, attemptID string, msg workerMsg) bool {
	// Send while holding the same lock that removeWaiter uses. Either the
	// event is enqueued before the waiter is removed (and the dispatcher will
	// drain it after removeWaiter), or the waiter is already gone and the
	// caller routes the event through handleUnrouted. No event can land in an
	// orphaned channel.
	m.waitersMu.Lock()
	defer m.waitersMu.Unlock()
	w := m.waiters[attemptID]
	if w == nil || w.deviceID != deviceID {
		return false
	}
	select {
	case w.ch <- msg:
		return true
	default:
		return false
	}
}

func (m *Manager) handleMessage(c *client, data []byte) {
	var msg workerMsg
	if err := json.Unmarshal(data, &msg); err != nil {
		slog.Warn("worker message invalid json", "device_id", c.deviceID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch msg.Type {
	case TypeHello, TypeHeartbeat:
		tel := store.Telemetry{
			BatteryLevel:   msg.BatteryLevel,
			IsCharging:     msg.IsCharging,
			Model:          msg.Model,
			AndroidVersion: msg.AndroidVersion,
			AppVersion:     msg.AppVersion,
			Sims:           msg.Sims,
		}
		if err := m.st.ApplyTelemetry(ctx, c.deviceID, tel); err != nil {
			slog.Warn("apply telemetry failed", "device_id", c.deviceID, "err", err)
		}
		if msg.Type == TypeHello {
			m.sendConfig(ctx, c.deviceID)
		} else {
			m.hub.Send(c.deviceID, heartbeatAckMsg{Type: TypeHeartbeatAck, ServerTime: m.now().UnixMilli()})
		}
	case TypeJobDelivered, TypeJobDeliveryFailed:
		go m.applyDelivery(c.deviceID, msg)
	case TypeJobAccept, TypeJobReject, TypeJobStarted, TypeJobSent, TypeJobFailed:
		if msg.AttemptID == "" {
			return
		}
		if !m.routeWaiter(c.deviceID, msg.AttemptID, msg) {
			go m.handleUnrouted(c.deviceID, msg)
		}
	default:
		slog.Debug("worker message ignored", "device_id", c.deviceID, "type", msg.Type)
	}
}

func (m *Manager) sendConfig(ctx context.Context, deviceID int64) {
	sims, err := m.st.ListSimsByDevice(ctx, deviceID)
	if err != nil {
		slog.Warn("load sims for config failed", "device_id", deviceID, "err", err)
		return
	}
	cfg := configMsg{
		Type:                     TypeConfig,
		HeartbeatIntervalSeconds: int(DefaultHeartbeatInterval / time.Second),
		OfflineAfterSeconds:      int(m.offlineAfter / time.Second),
		ServerTime:               m.now().UnixMilli(),
	}
	for _, s := range sims {
		cfg.Sims = append(cfg.Sims, simConfig{
			Slot:               s.Slot,
			Active:             s.IsActive && s.IsPresent,
			DailyLimit:         s.DailyLimit,
			MinIntervalSeconds: s.MinIntervalSeconds,
		})
	}
	m.hub.Send(deviceID, cfg)
}

// --- Selection ---------------------------------------------------------------

type candidate struct {
	sim         store.Sim
	device      store.Device
	usage       store.SimUsage
	tier        int
	utilization float64
}

// pickCandidate must be called with m.mu held so reservations and lastReserved
// checks are atomic with selection.
func (m *Manager) pickCandidate(ctx context.Context, appID int64, settings store.Settings, excluded map[int64]bool) (*candidate, error) {
	sims, err := m.st.ListAllSims(ctx)
	if err != nil {
		return nil, err
	}
	devices, err := m.st.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	now := m.now()
	start, end := settings.DayBounds(now)
	usage, err := m.st.SimUsageForRange(ctx, start, end)
	if err != nil {
		return nil, err
	}
	reservations, err := m.st.AttemptReservations(ctx)
	if err != nil {
		return nil, err
	}
	byDevice := make(map[int64]store.Device, len(devices))
	for _, d := range devices {
		byDevice[d.ID] = d
	}
	nowMs := now.UnixMilli()
	var candidates []candidate
	for _, sim := range sims {
		if excluded[sim.ID] || !sim.IsActive || !sim.IsPresent || sim.PhoneNumber == nil || *sim.PhoneNumber == "" || sim.DailyLimit <= 0 {
			continue
		}
		dev, ok := byDevice[sim.DeviceID]
		if !ok || dev.Status != "active" || !m.hub.Online(dev.ID) {
			continue
		}
		// Reservations live in SQLite while the job is queued, so ambiguous
		// attempts survive reconnects/restarts and cannot be bypassed.
		if reservations.OpenBySim[sim.ID] > 0 || reservations.OpenByDevice[dev.ID] >= dev.MaxInflight {
			continue
		}
		u := usage[sim.ID]
		if u.Sent+reservations.OpenBySim[sim.ID] >= sim.DailyLimit {
			continue
		}
		last := u.LastSentAt
		if la := reservations.LastAttempt[sim.ID]; la > last {
			last = la
		}
		if sim.MinIntervalSeconds > 0 && last > 0 && nowMs-last < int64(sim.MinIntervalSeconds)*1000 {
			continue
		}
		tier := 2
		switch {
		case sim.TitularAppID != nil && *sim.TitularAppID == appID:
			tier = 0
		case sim.TitularAppID == nil:
			tier = 1
		case !settings.AllowCrossAppFallback:
			continue
		}
		util := float64(u.Sent) / float64(sim.DailyLimit)
		candidates = append(candidates, candidate{sim: sim, device: dev, usage: u, tier: tier, utilization: util})
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.utilization != b.utilization {
			return a.utilization < b.utilization
		}
		if a.usage.Sent != b.usage.Sent {
			return a.usage.Sent < b.usage.Sent
		}
		return a.sim.ID < b.sim.ID
	})
	return &candidates[0], nil
}

// --- Dispatch ----------------------------------------------------------------

// Dispatch runs the offer/accept/commit/send handshake in a goroutine and
// reports the outcome on the returned buffered channel.
func (m *Manager) Dispatch(req DispatchRequest) <-chan Outcome {
	out := make(chan Outcome, 1)
	go func() {
		out <- m.dispatch(context.Background(), req)
	}()
	return out
}

func (m *Manager) failDispatch(ctx context.Context, jobID, code string) {
	_, _ = m.st.MarkJobFailedDispatch(ctx, jobID, code, m.now().UnixMilli())
}

func (m *Manager) dispatch(ctx context.Context, req DispatchRequest) Outcome {
	excluded := map[int64]bool{}
	lastFail := ""
	startedAt := m.now()
	for {
		now := m.now()
		nowMs := now.UnixMilli()
		if req.ExpiresAt > 0 && nowMs >= req.ExpiresAt-250 {
			m.failDispatch(ctx, req.JobID, "expired")
			return Outcome{Status: OutcomeFailed, FailureCode: "expired"}
		}
		if m.dispatchMax > 0 && now.Sub(startedAt) >= m.dispatchMax {
			m.failDispatch(ctx, req.JobID, "dispatch_timeout")
			return Outcome{Status: OutcomeFailed, FailureCode: "dispatch_timeout"}
		}

		settings, err := m.st.GetSettings(ctx)
		if err != nil {
			slog.Error("dispatch load settings failed", "job_id", req.JobID, "err", err)
			m.failDispatch(ctx, req.JobID, "internal_error")
			return Outcome{Status: OutcomeFailed, FailureCode: "internal_error"}
		}
		if !settings.SendingEnabled {
			// Emergency kill switch flipped after the OTP was accepted.
			m.failDispatch(ctx, req.JobID, "sending_disabled")
			return Outcome{Status: OutcomeFailed, FailureCode: "sending_disabled"}
		}

		// Pick and create the attempt under the same lock so concurrent
		// dispatches cannot select the same SIM/device before the DB row exists.
		m.mu.Lock()
		cand, err := m.pickCandidate(ctx, req.AppID, settings, excluded)
		var attempt *store.SMSAttempt
		if err == nil && cand != nil {
			attempt = &store.SMSAttempt{JobID: req.JobID, SimID: cand.sim.ID, DeviceID: cand.device.ID}
			err = m.st.CreateAttempt(ctx, attempt)
		}
		m.mu.Unlock()
		if err != nil {
			slog.Error("dispatch prepare attempt failed", "job_id", req.JobID, "err", err)
			m.failDispatch(ctx, req.JobID, "internal_error")
			return Outcome{Status: OutcomeFailed, FailureCode: "internal_error"}
		}
		if cand == nil {
			code := "no_device"
			if lastFail != "" {
				code = lastFail
			}
			m.failDispatch(ctx, req.JobID, code)
			return Outcome{Status: OutcomeFailed, FailureCode: code}
		}

		simID, devID := cand.sim.ID, cand.device.ID
		wch := m.addWaiter(attempt.ID, devID)

		offer := jobOfferMsg{
			Type: TypeJobOffer, JobID: req.JobID, AttemptID: attempt.ID, SimID: simID,
			Slot: cand.sim.Slot, Phone: req.Recipient, Body: req.Body, ExpiresAt: req.ExpiresAt,
		}
		if !m.hub.Send(devID, offer) {
			m.removeWaiter(attempt.ID)
			_, _ = m.st.MarkAttemptFailed(ctx, attempt.ID, "device_disconnected", m.now().UnixMilli())
			excluded[simID] = true
			lastFail = "device_disconnected"
			continue
		}

		// Phase 1: accept or reject the offer.
		acceptTimer := time.NewTimer(m.acceptTimeout)
		accepted := false
		failCode := ""
		for !accepted && failCode == "" {
			select {
			case msg := <-wch:
				switch msg.Type {
				case TypeJobAccept:
					accepted = true
				case TypeJobReject:
					failCode = cleanReason(msg.Reason, "rejected")
				case TypeDisconnected:
					failCode = "device_disconnected"
				}
			case <-acceptTimer.C:
				failCode = "accept_timeout"
			}
		}
		acceptTimer.Stop()
		if !accepted {
			m.removeWaiter(attempt.ID)
			_, _ = m.st.MarkAttemptFailed(ctx, attempt.ID, failCode, m.now().UnixMilli())
			excluded[simID] = true
			lastFail = failCode
			continue
		}

		nowMs = m.now().UnixMilli()
		_, _ = m.st.MarkAttemptAccepted(ctx, attempt.ID, nowMs)
		if req.ExpiresAt > 0 && nowMs >= req.ExpiresAt-250 {
			m.removeWaiter(attempt.ID)
			_, _ = m.st.MarkAttemptFailed(ctx, attempt.ID, "expired", nowMs)
			m.failDispatch(ctx, req.JobID, "expired")
			return Outcome{Status: OutcomeFailed, FailureCode: "expired"}
		}
		_, _ = m.st.MarkAttemptCommitted(ctx, attempt.ID, nowMs)
		commit := jobCommitMsg{Type: TypeJobCommit, JobID: req.JobID, AttemptID: attempt.ID}
		if !m.hub.Send(devID, commit) {
			// The commit was never queued: the worker will not send. Safe failover.
			m.removeWaiter(attempt.ID)
			_, _ = m.st.MarkAttemptFailed(ctx, attempt.ID, "device_disconnected", m.now().UnixMilli())
			excluded[simID] = true
			lastFail = "device_disconnected"
			continue
		}

		// Phase 2: wait for SENT OK or explicit send failure. After a queued
		// commit, timeouts/disconnects are ambiguous and must not fail over.
		resultTimer := time.NewTimer(m.resultTimeout)
		gotSent := false
		sentCode := 0
		failCode = ""
		ambiguous := false
		for !gotSent && failCode == "" && !ambiguous {
			select {
			case msg := <-wch:
				switch msg.Type {
				case TypeJobStarted:
					_, _ = m.st.MarkAttemptStarted(ctx, attempt.ID, m.now().UnixMilli())
				case TypeJobSent:
					gotSent = true
					if msg.ResultCode != nil {
						sentCode = *msg.ResultCode
					}
				case TypeJobFailed:
					code := cleanReason(msg.Reason, "send_failed")
					if code == "interrupted" {
						// Ambiguous send: never treat as a definitive failure or
						// fail over; wait for a late receipt or controlled expiry.
						ambiguous = true
					} else {
						failCode = code
					}
				case TypeDisconnected:
					ambiguous = true
				}
			case <-resultTimer.C:
				ambiguous = true
			}
		}
		resultTimer.Stop()
		m.removeWaiter(attempt.ID)
		if gotSent {
			if err := m.markSent(ctx, attempt.ID, sentCode); err != nil {
				slog.Error("mark sent failed", "attempt_id", attempt.ID, "err", err)
			}
			return Outcome{Status: OutcomeSent}
		}
		if failCode != "" {
			// After commit there is no failover: the SMS may have reached the
			// radio even when SENT failed. Mark the attempt and the OTP failed
			// terminally for this request; the client must request a new OTP.
			_, _ = m.st.MarkAttemptFailed(ctx, attempt.ID, failCode, m.now().UnixMilli())
			m.failDispatch(ctx, req.JobID, failCode)
			return Outcome{Status: OutcomeFailed, FailureCode: failCode}
		}
		// Ambiguous result (e.g. timer or disconnect won the select while a
		// terminal event was already buffered). Drain the buffer so a result
		// that did arrive is not lost; otherwise leave the job queued (with its
		// attempt reservation held in SQLite) for a late receipt or expiry.
		lateSent, lateFail := m.drainBufferedEvents(devID, wch)
		if lateSent {
			return Outcome{Status: OutcomeSent}
		}
		if lateFail != "" {
			return Outcome{Status: OutcomeFailed, FailureCode: lateFail}
		}
		return Outcome{Status: OutcomePending}
	}
}

// drainBufferedEvents processes terminal worker events that were already in
// the waiter channel when the result select exited as ambiguous.
func (m *Manager) drainBufferedEvents(deviceID int64, ch chan workerMsg) (lateSent bool, lateFail string) {
	for {
		select {
		case msg := <-ch:
			if msg.Type == TypeDisconnected {
				continue
			}
			if msg.Type == TypeJobSent {
				lateSent = true
			}
			if msg.Type == TypeJobFailed {
				code := cleanReason(msg.Reason, "send_failed")
				if code != "interrupted" {
					lateFail = code
				}
			}
			m.handleUnrouted(deviceID, msg)
		default:
			return lateSent, lateFail
		}
	}
}

func cleanReason(reason, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(reason)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
		if b.Len() >= 48 {
			break
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

// markSent persists SENT for an attempt and snapshots the job cost. It is
// idempotent and also used for late worker events after an ambiguous outcome.
func (m *Manager) markSent(ctx context.Context, attemptID string, resultCode int) error {
	now := m.now().UnixMilli()
	a, err := m.st.GetAttempt(ctx, attemptID)
	if err != nil {
		return err
	}
	if _, err := m.st.MarkAttemptSent(ctx, attemptID, resultCode, now); err != nil {
		return err
	}
	j, err := m.st.GetJob(ctx, a.JobID)
	if err != nil {
		return err
	}
	// Only compute/snapshot cost when the job can still transition to sent
	// (queued, or failed-dispatch-expired awaiting a late SENT). Other
	// terminal states only need delivery reconciliation.
	canSend := j.Status == "queued" || (j.Status == "failed" && j.FailureStage != nil && *j.FailureStage == "dispatch" &&
		j.SentAt == nil && j.FailureCode != nil && (*j.FailureCode == "expired" || *j.FailureCode == "interrupted" || *j.FailureCode == "dispatch_timeout"))
	if canSend {
		settings, err := m.st.GetSettings(ctx)
		if err != nil {
			return err
		}
		sim, err := m.st.GetSim(ctx, a.SimID)
		if err != nil {
			return err
		}
		titularID, err := m.st.TitularSimIDForApp(ctx, j.AppID)
		if err != nil {
			return err
		}
		isFallback := titularID != 0 && titularID != sim.ID
		costSaldo, costCUP := store.EffectiveSMSCost(settings, sim)
		if _, err := m.st.MarkJobSent(ctx, j.ID, a.SimID, a.DeviceID, isFallback, costSaldo, costCUP, now); err != nil {
			return err
		}
	}
	return m.reconcileStoredDelivery(ctx, j.ID, attemptID)
}

// reconcileStoredDelivery applies a delivery receipt that arrived before the
// send confirmation was committed. The worker can report DELIVERED ahead of
// SENT; applyDelivery stores the raw code and retries briefly while the job is
// still queued, so markSent closes that race as soon as the job becomes "sent".
func (m *Manager) reconcileStoredDelivery(ctx context.Context, jobID, attemptID string) error {
	a, err := m.st.GetAttempt(ctx, attemptID)
	if err != nil || a.DeliveryResultCode == nil {
		return err
	}
	code := *a.DeliveryResultCode
	now := m.now().UnixMilli()
	if deliveryReceiptOK(code) {
		_, err = m.st.MarkJobDelivered(ctx, jobID, now)
		return err
	}
	_, err = m.st.MarkJobDeliveryFailed(ctx, jobID, "delivery_failed_"+strconv.Itoa(code), now)
	return err
}

// deliveryReceiptOK mirrors the worker's SmsStatusReceiver classification:
// Activity.RESULT_OK (-1) or 0 mean the operator confirmed delivery.
func deliveryReceiptOK(code int) bool { return code == -1 || code == 0 }

// handleUnrouted processes late worker events whose dispatch waiter is gone.
func (m *Manager) handleUnrouted(deviceID int64, msg workerMsg) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := m.st.GetAttempt(ctx, msg.AttemptID)
	if err != nil || a.DeviceID != deviceID {
		return
	}
	now := m.now().UnixMilli()
	switch msg.Type {
	case TypeJobStarted:
		_, _ = m.st.MarkAttemptStarted(ctx, msg.AttemptID, now)
	case TypeJobSent:
		code := 0
		if msg.ResultCode != nil {
			code = *msg.ResultCode
		}
		if err := m.markSent(ctx, msg.AttemptID, code); err != nil {
			slog.Error("late job_sent failed", "attempt_id", msg.AttemptID, "err", err)
		}
	case TypeJobFailed:
		code := cleanReason(msg.Reason, "send_failed")
		if code == "interrupted" {
			// Ambiguous post-commit failure: leave the attempt/job open for a
			// late SENT/DELIVERED or controlled expiry (no failover).
			return
		}
		if changed, _ := m.st.MarkAttemptFailed(ctx, msg.AttemptID, code, now); changed {
			j, err := m.st.GetJob(ctx, a.JobID)
			if err == nil && j.Status == "queued" {
				_, _ = m.st.MarkJobFailedDispatch(ctx, j.ID, code, now)
			}
		}
	}
}

// applyDelivery applies delivery receipts that can arrive before or shortly
// after job_sent. It stores the raw code first, then retries briefly while the
// job is still queued; if the send confirmation lands after that window,
// markSent reconciles the stored receipt via reconcileStoredDelivery.
func (m *Manager) applyDelivery(deviceID int64, msg workerMsg) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a, err := m.st.GetAttempt(ctx, msg.AttemptID)
	if err != nil || a.DeviceID != deviceID {
		return
	}
	code := 0
	if msg.ReceiptCode != nil {
		code = *msg.ReceiptCode
	} else if msg.ResultCode != nil {
		code = *msg.ResultCode
	}
	_ = m.st.SetAttemptDeliveryResult(ctx, a.ID, code)
	for attempt := 0; attempt < 8; attempt++ {
		now := m.now().UnixMilli()
		var changed bool
		if msg.Type == TypeJobDelivered {
			changed, err = m.st.MarkJobDelivered(ctx, a.JobID, now)
		} else {
			changed, err = m.st.MarkJobDeliveryFailed(ctx, a.JobID, "delivery_failed_"+strconv.Itoa(code), now)
		}
		if err != nil {
			slog.Warn("apply delivery failed", "job_id", a.JobID, "err", err)
			return
		}
		if changed {
			return
		}
		j, err := m.st.GetJob(ctx, a.JobID)
		if err != nil {
			return
		}
		if j.Status != "queued" {
			// Already delivered/failed (duplicate receipt) or terminal.
			if j.Status == "failed" && j.FailureStage != nil && *j.FailureStage == "delivery" && msg.Type == TypeJobDeliveryFailed {
				return
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}
