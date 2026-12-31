# Goldfish adversarial audit — worker protocol, pool, failover, public API

Date: 2026-12-31
Repo audited (read-only): `C:\Rolando\AProjects\open_cuotp` (HEAD `77c6e79` + doc commits; `git status` only showed pre-existing untracked `docs/audits/` — not touched by this audit).
Probe copy: `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-pool` (repo copied there; probes added only in the copy).

Scope: worker protocol, WebSocket hub, SIM/device selection, failover, handshake state machine, concurrency/races, timeouts, reconnect/replay/reconciliation, delivery receipts, dispatch behaviour, public API of `/v1/otp/send`, `/v1/otp/verify`, `/v1/otp/requests/{id}`, `/healthz`, worker pairing/WS. Security topics excluded.

Probe files in the temp copy:
- `internal/pool/probe_test.go` (expiry race, per-SIM limit overshoot, ambiguous `interrupted` failure, routeWaiter tight loop)
- `internal/pool/probe_race_instrumented_test.go` + one test-only hook (`probeAfterWaiterLookup`) added to `internal/pool/manager.go` **in the temp copy only** to deterministically widen the existing `routeWaiter` lookup→send window
- `internal/service/probe_test.go` (failed-dispatch limits, expired-queued status divergence, verified-queued-at-expiry, replay vs prefix change)
- `web/probe_test.go` (HTTP-level 503 no_device key/cooldown trap)

Baseline in temp copy: `go test -count=1 ./internal/pool ./internal/service ./web` → all `ok` (Windows Defender causes the usual `unlinkat` cleanup exit 1 after tests pass).

## Summary (ordered)

| ID | Sev | Status | Title | Main locations |
|---|---|---|---|---|
| EGM-POOL-01 | P2 | VERIFIED | Failed dispatch poisons Idempotency-Key, burns recipient cooldown and recipient daily OTP quota | `internal/service/service.go:125-136,171-199`, `internal/service/service.go:342-355`, `internal/store/otp_jobs.go:529-544` |
| EGM-POOL-02 | P2 | VERIFIED | `ExpireStale` fails queued jobs that were actually sent/verified; races `markSent` near expiry (200 sent + failed job/OTP) | `internal/store/otp_jobs.go:426-448,499-525`, `internal/pool/manager.go:510-516,580-614` |
| EGM-POOL-03 | P2 | VERIFIED | Lost worker event race: `routeWaiter` lookup/send detached from waiter removal + drain; channel-full drops silently | `internal/pool/manager.go:163-176,206-212,509,528-560` |
| EGM-POOL-04 | P2 | VERIFIED | Per-SIM daily limit (and in-memory reservations) not reserved for ambiguous/pending jobs → limit overshoot | `internal/pool/manager.go:253-340,528-536`, `internal/store/devices.go:529-549` |
| EGM-POOL-05 | P2 | VERIFIED (server repro; Android source trace) | Worker `sweepStaleSending` turns ambiguous `sending` into definitive `job_failed "interrupted"`; server fails OTP permanently and ignores later SENT; post-commit failover invariant mismatch | `WorkerService.kt:452-495`, `JobStore.kt:126-145`, `internal/pool/manager.go:517-522,659-666`, `internal/store/otp_jobs.go:452-470` |
| EGM-POOL-06 | P3 | VERIFIED | Expired-before-send status flips `expired`↔`failed` depending on Verify vs `ExpireStale` order; Verify returns 410 vs 409 | `internal/service/service.go:405-411,474-478`, `internal/store/otp_jobs.go:508-522` |
| EGM-POOL-07 | P3 | VERIFIED | Idempotent replay broken by `allowed_prefixes` change (400 `disallowed_prefix` instead of replay) | `internal/service/service.go:125-149,326-364` |
| EGM-POOL-08 | P3 | SUSPECTED (code trace) | Snapshot after commit + lost commit frame / server restart: accepted/committed local job never replayed/recommitted; 202 pending stuck until TTL expiry with no SMS | `WorkerService.kt:346-358,483-495,503-520`, `Wire.kt:31-57`, `JobStore.kt:205-217`, `internal/pool/manager.go:481-536` |
| EGM-POOL-09 | P3 | SUSPECTED (code trace) | Android startup `recoverCommittedJobs` uses `serverOffsetMs=0` (phone wall clock) before `welcome` sets server time | `WorkerService.kt:90-91,110-129,274,346-358,483-495` |

No P0/P1 found in this domain. Highest-impact verified issues are P2.

---

## EGM-POOL-01 — P2 — VERIFIED — Failed dispatch poisons Idempotency-Key and burns recipient cooldown + daily OTP quota

**Files**
- `internal/service/service.go:125-136` (prefix validation before replay), `:171-199` (cooldown / recipient daily limit checks), `:269-275` (OTP+job row inserted before dispatch), `:326-364` (`replayIfExists` maps failed job forever)
- `internal/service/service.go:301-307` (503/502 mapping)
- `internal/store/otp_jobs.go:529-536` (`LastOTPRequestTime` counts every `otp_requests` row regardless of status)
- `internal/store/otp_jobs.go:538-544` (`CountOTPRequestsByPhoneInRange` counts every row regardless of status)
- `web/api.go:71-94` (`handleSend` status mapping)
- `internal/service/service_test.go:258-272` (existing test codifies replay of failed key returning same 503/502)

**Impact**
A transient dispatch failure (e.g. both phones offline → `503 no_device`, or kill switch → `503 sending_disabled`, or `502 send_failed`) persists an `otp_requests` row with status `failed` and its `sms_jobs` row failed-before-send. Consequences:

1. The caller's `Idempotency-Key` is permanently poisoned: repeating the same key after devices come back returns the stored `503 no_device` / `sending_disabled` / `502` forever (`replayIfExists` branch `case "failed"` with `j.SentAt == nil`, `service.go:342-355`). For 503 the error message does not tell the client to use a new key (only the 502 branch says `usa una nueva Idempotency-Key`).
2. Retrying with a new key does not work either:
   - `LastOTPRequestTime` includes the failed row → immediate retry is blocked by `429 cooldown` (default 60 s; `service.go:171-190`).
   - `CountOTPRequestsByPhoneInRange` includes failed rows → the failed attempt permanently consumes one of the recipient's `max_otp_per_recipient_per_day` slots (default 10; if set to 1, the recipient is blocked for the rest of the day across all apps; `service.go:191-199`). This is inconsistent with app/global quotas, which correctly count only sent + queued jobs (`UsageInRange`, `internal/store/queries.go:306-323`).
3. Note: part (1) is currently intentional/tested (`TestVerifyLockExpiryAndFailedDispatch`, `service_test.go:269-272`), but combined with (2) the only documented workaround ("usa nueva Idempotency-Key") is itself blocked by cooldown/recipient quota even though no SMS was ever sent. This is directly relevant to the production event noted in the brief (two 503 failures persisted).

**Repro / evidence**
Temp copy probes:

`go test -count=1 -v -run TestProbeFailedDispatchConsumesRecipientLimits ./internal/service`
```
first send (no device): status=503 code=no_device
retry same idempotency key after device back: status=503 code=no_device
retry with new key immediately: status=429 code=cooldown retry_after=61
retry with new key after cooldown: status=429 code=recipient_daily_limit
otp_requests rows for recipient (none sent): 1, dispatch calls: 1, fake mode=sent
```
(Setting: cooldown 60 s, `MaxOTPPerRecipientPerDay=1`; a single `no_device` failure row consumes both the immediate retry window and the recipient's daily slot. Even with default max 10/day, ten failed attempts during an outage lock the recipient for the day and every single failure costs a 60 s cooldown when a device returns.)

HTTP-level probe: `go test -count=1 -v -run TestProbeHTTPNoDevicePoisonsKeyAndCooldown ./web`
```
1) no device yet: HTTP 503 map[error:no_device failure_code:no_device message:no hay teléfonos disponibles para enviar]
(healthy paired worker + active SIM connected, hello/config exchanged)
2) same key with healthy worker online: HTTP 503 map[error:no_device ...]   (worker receives no job_offer at all)
3) new key, retry immediately: HTTP 429 map[error:cooldown message=espera 60 s antes de reenviar a este número retry_after_seconds:60]
```

**Recommended direction (do not implement here)**
- Exclude failed-before-send requests from recipient cooldown and recipient daily-count queries (or record dispatch-failure state separately from an OTP request that was actually issued/sent); app/global quota already frees failed dispatch jobs.
- Decide and document key semantics for transient dispatch failures: either allow same-key retry when no SMS was ever attempted/sent (delete or reuse the failed row/key), or return a distinct error that explicitly requires a new key on 503 too, and ensure that new-key retry is not blocked by cooldown/recipient quota.
- Align the existing `service_test.go:269-272` expectation if semantics change.

---

## EGM-POOL-02 — P2 — VERIFIED — `ExpireStale` fails queued jobs that were actually sent/verified; races `markSent` near expiry

**Files**
- `internal/store/otp_jobs.go:499-525` (`ExpireStale`: fails open attempts and queued jobs solely on `otp_requests.expires_at <= now`; then OTP status `failed` only if still `pending`)
- `internal/store/otp_jobs.go:426-448` (`MarkJobSent ... WHERE id=? AND status='queued'`; 0 rows → silently returns `nil`, `changed=false`)
- `internal/pool/manager.go:580-614` (`markSent` ignores `MarkJobSent` changed=false and returns nil; skips reconcile if `j.Status != "queued"`)
- `internal/pool/manager.go:510-516` (dispatch returns `OutcomeSent` whenever `gotSent` even if DB job is already failed)
- `internal/pool/manager.go:365-368,462-468` (dispatch allows offer/commit until `expires_at - 250 ms`)
- `internal/pool/manager.go:88-93` (`Run` calls `ExpireStale` every 20 s; default `defaultExpireEvery=20s`, `protocol.go:36`)
- `internal/service/service.go:413-431` (Verify accepts a correct code on a `pending` OTP even while its job is still queued)

**Impact**
`ExpireStale` assumes any still-`queued` job for an expired OTP was never sent. That is false in several real interleavings:

1. **Late commit / slow SENT near expiry**: server allows commit until `expires_at - 250 ms`; Android SENT broadcasts can take seconds (production observed Redmi 8 ~6 s from start to SENT per `docs/egm/review-goldfish.md` A1). If commit occurs near expiry (e.g. after failover attempts consume up to dispatchMax 28 s with an app TTL override of 30 s, or worker process recovered near expiry), the SMS can be handed to the network before/around expiry, then an `ExpireStale` tick (every 20 s) marks the attempt failed, job failed `dispatch/expired`, and OTP `failed`. When `job_sent` arrives shortly after, `MarkAttemptSent` is a no-op (attempt failed), `MarkJobSent` is a no-op (job not queued), `markSent` returns nil and dispatch still returns `OutcomeSent` → API responds `200 {"status":"sent"}` while the stored job/OTP are `failed`; cost is not snapshotted; `POST /v1/otp/verify` returns `409 otp_unavailable` for a code the user actually received; a later DELIVERED receipt is ignored (`MarkJobDelivered` requires `sent`).
2. **Verified OTP with queued job**: if the SMS reached the user but the SENT event was lost/delayed (see EGM-POOL-03), the user can verify successfully (`service.go:413-419` sets OTP `verified` with job still `queued`). At TTL expiry, `ExpireStale` fails the queued job regardless of OTP status. Result: `GET /v1/otp/requests/{id}` shows `status:"verified"` together with `send_status:"failed"`, no `sent_at`, no cost; metrics count the request as verified but the SMS as dispatch-failed and spend missing.
3. Same job failure handling also defeats the early-delivery reconciliation path if `ExpireStale` wins before `job_sent`.

**Repro / evidence**

Pool probe (`internal/pool/probe_test.go`): short-lived OTP (expires_at set 900 ms ahead, commit immediately, worker waits before sending `job_sent`), call `ExpireStale` after expiry, then deliver `job_sent`:
`go test -count=1 -v -run TestProbeExpireStaleVsLateSent ./internal/pool`
```
outcome={Status:sent FailureCode:} job.status=failed failure_stage=dispatch failure_code=expired sent_at=<nil> cost_cup=<nil> otp.status=failed
---
PASS
```
(Dispatch returned `OutcomeSent` while the persisted job/OTP are failed and cost/sent_at are nil.)

Service probe (`internal/service/probe_test.go`), pending job, correct code verified, then clock advances past TTL and `ExpireStale` runs:
`go test -count=1 -v -run TestProbeVerifiedQueuedJobFailedAtExpiry ./internal/service`
```
verified OTP after ExpireStale: status=verified send_status=failed job.status=failed failure_stage=dispatch failure_code=expired sent_at=<nil>
```

**Recommended direction (do not implement here)**
- Do not let `ExpireStale` fail a queued job whose attempt has reached `committed`/`started` (or that has a recorded delivery receipt / a `verified` OTP); keep it queued/pending until worker event or a distinct ambiguous timeout policy, or give a reconciliation window and only fail attempts still `offered`/`accepted`.
- Make `markSent`/delivery handlers able to reconcile a job that was failed as expired (`failed`/stage `dispatch`/code `expired`) if a real SENT/DELIVERED arrives later (including cost snapshot, attempt state, OTP not left unusable), or gate `ExpireStale` on attempt state so this state cannot arise.
- Ensure `ExpireStale` never fails a job when the OTP is already `verified` from a received code; reflect expiry consistently in `GetRequestStatus`.

---

## EGM-POOL-03 — P2 — VERIFIED — Lost worker event race: `routeWaiter` lookup/send separated from waiter removal/drain; channel-full silently dropped

**Files**
- `internal/pool/manager.go:163-176` (`routeWaiter`: reads `m.waiters[attemptID]` under `RLock`, releases lock, then `select { case w.ch <- msg: default: }` and returns `true` even on default/full)
- `internal/pool/manager.go:206-212` (`handleMessage`: calls `routeWaiter`; only if it returns `false` does it spawn `go m.handleUnrouted(...)`)
- `internal/pool/manager.go:509` (`removeWaiter` before result handling/drain)
- `internal/pool/manager.go:528-535` (ambiguous branch drains buffer)
- `internal/pool/manager.go:542-560` (`drainBufferedEvents` returns on `default` when channel currently empty)

**Impact**
There is a time-of-check/time-of-use race between `routeWaiter` and the dispatch waiter lifecycle:

1. readPump's `routeWaiter` finds the waiter under `RLock` and releases the lock.
2. Dispatch's result phase exits on `resultTimeout` or `TypeDisconnected`, calls `removeWaiter(attemptID)`, then `drainBufferedEvents` sees the channel empty and returns.
3. `routeWaiter` resumes and pushes `job_sent`/`job_failed` into the now-orphaned channel and returns `true`, so `handleMessage` does **not** call `handleUnrouted`.

The worker event is stranded in an unreachable buffered channel and lost from the system. If it was `job_sent` (or a delivery receipt's SENT prefix), the job stays `queued` even though the SMS was sent and the worker thinks it was reported: client gets `202 pending`, polling stays `send_status:"queued"`, cost/sent_at are never recorded, and at TTL `ExpireStale` marks it failed expired (user received SMS but verify returns `409 otp_unavailable`). The same window exists around any timeout/disconnect exit; phase-1 accept/reject lost events are harmless because no commit was queued, phase-2 terminal events are not.

Additionally, `routeWaiter`'s `default` branch drops a message when the 8-slot waiter channel is full but still returns `true`, so `handleUnrouted` is skipped; this can drop a terminal event silently under replay bursts/buggy workers.

**Repro / evidence**
- Uninstrumented tight loop (`TestProbeRouteWaiterOrphanLoop`) hit 0/200000 in this scheduler run (window is tiny: only between `RUnlock` and the channel send), confirming it is a narrow race rather than a broad one.
- Deterministic instrumentation in the temp copy only (added hook after waiter lookup in `routeWaiter`; real production code has the same ordering without the hook). `go test -count=1 -v -run TestProbeRouteWaiterOrphanInstrumented ./internal/pool`:
```
dispatch outcome while routeWaiter paused: {Status:pending FailureCode:}
after routeWaiter resumed: job.status=queued sent_at=<nil> cost_cup=<nil> otp.status=pending
```
The paused `routeWaiter` had already looked up the waiter, dispatch timed out 250 ms later, removed the waiter and drained an empty channel; when resumed, `routeWaiter` pushed `job_sent` into the orphan channel, returned `true`, and `handleUnrouted` was never invoked (job remains queued).

**Recommended direction (do not implement here)**
- Make waiter claim/delivery atomic with removal: e.g. mark waiter closed under `waitersMu` before removal and have `routeWaiter` hold `RLock` while sending (buffered send is non-blocking) so remove/drain cannot miss a lookup; or have the waiter own a drop/closed flag checked under the same lock.
- If the channel is full or closed, `routeWaiter` must return `false` (or fall back to `handleUnrouted` / a synchronous non-blocking delivery outside the lock) instead of returning `true` after dropping.
- Ensure `drainBufferedEvents` + `removeWaiter` ordering is synchronized with routing (remove after final drain or re-check channel after removal with route fallback).

---

## EGM-POOL-04 — P2 — VERIFIED — Per-SIM daily limit not reserved for ambiguous/pending jobs → limit overshoot

**Files**
- `internal/pool/manager.go:253-325` (`pickCandidate`: uses `SimUsageForRange` + in-memory `inflightSim`/`inflightDev`; checks `u.Sent >= sim.DailyLimit` at `:285-288`; `inflightSim` at `:282`)
- `internal/pool/manager.go:386-393` (reservation only in memory for active dispatch)
- `internal/pool/manager.go:327-340` (`release` decrements in-memory maps)
- `internal/pool/manager.go:528-536` (ambiguous result calls `release(simID, devID)` even though the worker may still send the committed job)
- `internal/store/devices.go:528-549` (`SimUsageForRange` counts only `sent_at IS NOT NULL`; queued/committed jobs excluded)
- Contrast: `internal/store/queries.go:303-323` (`UsageInRange` deliberately counts `status='queued'` for app/global quota/budget)

**Impact**
When a committed job ends ambiguous (`202 pending` after result timeout or disconnect), `inflightSim` is released and the job remains `status='queued'` with `sent_at IS NULL`. `pickCandidate` sees `u.Sent` excluding it and may immediately choose the same SIM again even though:
- that SIM's `daily_limit` is already effectively consumed by the unresolved job (worker may still send and later report `job_sent`), and
- `max_inflight`/per-SIM serialization is similarly only in-memory (also lost across server restart while committed jobs remain queued).

Result: the late `job_sent` for job A is accepted by `handleUnrouted`/`markSent` and the SIM ends up with more sent SMS than its configured `daily_limit` (extra saldo/CUP spend not budgeted, and Android/SIM protection limits exceeded). The same overshoot is possible after a server restart while committed attempts exist, because in-memory maps are empty and DB queued jobs are not counted in selection.

**Repro / evidence**
Pool probe (`internal/pool/probe_test.go`): SIM with `daily_limit=1`, job A committed then times out ambiguous (no SENT yet), then job B dispatched while A unresolved, then late SENT for A:
`go test -count=1 -v -run TestProbeSimDailyLimitOvershootAmbiguous ./internal/pool`
```
job A outcome (ambiguous): {Status:pending FailureCode:}
job B offered on sim_id=1 even though daily_limit=1 and job A is still unresolved on that SIM
sim daily_limit=1 sent_today=2 (jobA=sent sent_at=true, jobB=sent sent_at=true)
```

**Recommended direction (do not implement here)**
- Count unresolved queued jobs that have an attempt assigned to a SIM (or reserve per-SIM/day quota in DB at attempt creation) when selecting candidates, at least until the attempt reaches a terminal failed/expired state or the job is reconciled.
- Keep `inflightSim`/`inflightDev` reservations for ambiguous committed attempts until resolved/expired (or reconstruct reservations from DB on startup) so `max_inflight` and per-SIM serialization survive timeouts/restarts.
- Consider using the existing app/global `UsageInRange` pattern (sent + unresolved queued) for SIM selection.

---

## EGM-POOL-05 — P2 — VERIFIED (server repro; Android source trace) — Ambiguous `sending` → `job_failed "interrupted"` permanently fails OTP; post-commit failover invariant mismatch

**Files**
- Android `android/app/src/main/java/com/opencuotp/worker/service/WorkerService.kt:468-481` (`sweepStaleSending`: comment calls stuck `sending` jobs "ambiguous" yet marks them `failed` with error `interrupted` and pushes `job_failed`)
- `WorkerService.kt:452-466` (`startSmsForJob`: `markSending` before `SmsSender.send`, then sends `job_started`)
- `WorkerService.kt:322-335` (heartbeat runs `sweepStaleSending()` every heartbeat, threshold 120 s defined `STALE_SENDING_MS` at `:54`)
- Android `data/JobStore.kt:126-133` (`markSending` state transition before SmsManager call), `:135-145` (`markSent` only from `committed`/`sending` — a late SENT after failed is dropped), `:147-157` (`markFailed`)
- Android `net/Wire.kt:43-54` (failed without sent/delivery codes emits only `job_failed`; replays only terminal states)
- Server `internal/pool/manager.go:659-666` (`handleUnrouted` `job_failed`: marks attempt failed and if job queued calls `MarkJobFailedDispatch`)
- `internal/store/otp_jobs.go:452-470` (`MarkJobFailedDispatch` sets job failed `dispatch` and OTP `failed`)
- `internal/pool/manager.go:517-522` (phase-2 `job_failed` after `hub.Send(commit)==true` still reassigns/excludes SIM and continues loop)
- Docs/contract: `docs/design/opencuotp-v1.md:86-91` ("After commit the server never reassigns automatically, to avoid duplicate SMS"; failover only before sending), `internal/pool/README.md:26-34`, `README.md:51-55`
- `internal/pool/manager.go:640-668` (`handleUnrouted` only handles Started/Sent/Failed)

**Impact**
1. **Delivered SMS becomes a permanently failed OTP**: `markSending` is persisted before calling `SmsManager.sendTextMessage`. If the process dies/is killed around the send or the SENT broadcast is delayed/lost (radio sleep, reboot, SIM PIN, OEM quirk) for >120 s, `sweepStaleSending` marks the local job `failed/interrupted`. The server receives `job_failed "interrupted"` with no waiter (dispatch resultTimeout is 12 s) and `handleUnrouted` treats it as definitive pre-send failure: attempt failed, job failed `dispatch/interrupted`, OTP status `failed`. If the SMS actually went out (queued to radio before process kill or delayed receipt), the user receives a valid code, but `POST /v1/otp/verify` returns `409 otp_unavailable`; a later `job_sent`/`job_delivered` cannot recover because `MarkAttemptSent` excludes `failed` attempts, `MarkJobSent` requires `queued`, `MarkJobDelivered` requires `sent`, and Android's `markSent` also refuses state `failed`. Cost is not recorded. The worker's own comment acknowledges the state is ambiguous; the protocol treats it as final failure.
2. **Invariant mismatch / duplicate-SMS fragility**: after commit has been queued (`hub.Send(commit)==true`), an explicit `job_failed` received while the waiter is still alive (resultTimeout 12 s) causes phase 2 to mark the attempt failed, exclude the SIM and `continue`, offering the same job/code to another SIM (`manager.go:517-522`). This contradicts the documented "after commit never reassigns automatically" invariant and is only safe today because: (a) current worker emits `job_failed` after commit only for pre-send failures (`SmsSender.StartResult.Failed`, SENT error result, expired commit), and (b) the ambiguous `interrupted` sweep is thresholded at 120 s > 12 s result timeout so it cannot hit an active waiter. If either timing changes (different `resultTimeout`/`STALE_SENDING_MS`), a post-commit `job_failed` for a job whose SMS was actually sent would trigger failover and duplicate SMS (second code/SMS, double cost).

**Repro / evidence**
Server-side pool probe (`TestProbeAmbiguousInterruptedFailsJob`): worker accepts/commits, sends `job_started`, goes silent until `resultTimeout` (outcome pending), then sends `job_failed reason=interrupted`, then a late `job_sent`:
`go test -count=1 -v -run TestProbeAmbiguousInterruptedFailsJob ./internal/pool`
```
after interrupted: job.status=failed stage=dispatch code=interrupted otp.status=failed
after late job_sent: job.status=failed sent_at=<nil> cost_cup=<nil> otp.status=failed
```
Android trigger is verified from source: `sweepStaleSending` marks `sending` rows `failed/interrupted` (`WorkerService.kt:473-480`) after `STALE_SENDING_MS=120000` (`:54`), called at startup (`:121-128`) and every heartbeat (`:329-332`); `Wire.jobEvents` for that state emits only `job_failed` (`Wire.kt:52`); `JobStore.markSent` will drop a later SENT broadcast because state is `failed` (`JobStore.kt:142-144`).

**Recommended direction (do not implement here)**
- Distinguish definitive pre-send failures from ambiguous post-commit/post-start states. For `interrupted` (or any failure after `job_started`/`sending`), do not mark the OTP `failed`; keep job/OTP pending (or a distinct ambiguous state) so a later SENT/DELIVERED or expiry reconciles it, and do not allow definitive failure from `handleUnrouted` when the attempt already passed `commit`/`started`.
- Alternatively report a dedicated ambiguous code that server handles as pending until TTL; keep OTP verifiable if any SMS may have been delivered.
- Align failover rule with docs: only reassign on explicit safe pre-send rejections; after `commit` queued treat `job_failed` conservatively unless it carries an explicit "not sent" guarantee, and document/remove the timing dependency between `resultTimeout` and `STALE_SENDING_MS`.

---

## EGM-POOL-06 — P3 — VERIFIED — Expired-before-send status flips `expired` ↔ `failed`; Verify returns 410 vs 409 depending on ticker/Verify order

**Files**
- `internal/service/service.go:405-411` (`Verify`: status `expired` → 410 `otp_expired`; if pending and past expiry calls `SetOTPStatusAndClear(..., "expired", now)` and returns 410)
- `internal/service/service.go:462-487` (`GetRequestStatus`: reflects pending+past-expiry as `expired` in response even before persistence, `:474-478`)
- `internal/store/otp_jobs.go:508-522` (`ExpireStale`: sets job failed `expired`; sets OTP `failed` only `WHERE status='pending'`; leaves already-`expired` OTP as `expired`)
- `internal/service/service.go:398-407` (`Verify` maps status `failed` → 409 `otp_unavailable`, `expired` → 410 `otp_expired`)
- `internal/service/service.go:358-361` (`replayIfExists` for queued+expired returns 502 `send_failed`/`expired`)

**Impact**
For a request that expires while its job is still queued (never sent), the observable terminal state is order-dependent:
- Before ticker: `GET /v1/otp/requests/{id}` reports `status:"expired", send_status:"queued"`.
- If `Verify` runs first: OTP becomes persisted `expired`; later `ExpireStale` fails the job but leaves OTP `expired` → final `status:"expired", send_status:"failed"`, `Verify` always `410 otp_expired`.
- If `ExpireStale` runs first: OTP becomes persisted `failed` → final `status:"failed", send_status:"failed"`, `Verify` returns `409 otp_unavailable`.

Clients polling can see `pending → expired → failed` or `pending → expired` for the same logical outcome, and `Verify` error code/status switches (409 vs 410) depending on timing. Low impact (both are terminal failures, no SMS sent), but public API state is nondeterministic.

**Repro / evidence**
`go test -count=1 -v -run TestProbeExpiredQueuedStatusDivergence ./internal/service`
```
branch A (Verify first): poll1 status=expired send=queued | verify1 status=410 code=otp_expired | after ExpireStale: status=expired send=failed verify2 status=410 code=otp_expired
branch B (ExpireStale first): poll1 status=expired send=queued | after ExpireStale: status=failed send=failed verify status=409 code=otp_unavailable
```

**Recommended direction**
Define one terminal outcome for "expired before send" (e.g., keep `otp_requests.status='expired'` with job failure `dispatch/expired`, or make `GetRequestStatus`/Verify map it identically), and make `ExpireStale`/`Verify`/`GetRequestStatus` agree regardless of ordering.

---

## EGM-POOL-07 — P3 — VERIFIED — Idempotent replay broken by `allowed_prefixes` change

**Files**
- `internal/service/service.go:125-136` (`Send` normalizes phone, validates `AllowedByPrefixes`, then calls `replayIfExists` at `:134`)
- `internal/service/service.go:138-149` (second `replayIfExists` after lock)
- `internal/service/service.go:326-364` (`replayIfExists`)
- `README.md:114-115` (same Idempotency-Key + same phone+purpose "devuelve la misma solicitud")

**Impact**
After an admin changes `allowed_prefixes` (or the prefix list otherwise stops matching an already-created request's phone), retrying the original `Idempotency-Key` with the identical payload returns `400 disallowed_prefix` instead of replaying the existing request/result. Idempotency semantics should be stable for already-accepted requests. (Similarly, `app.IsActive` check at `service.go:107-109` rejects replay after deactivation, but that may be intentional access control; prefix drift is an unintended behavioural change.)

**Repro / evidence**
`go test -count=1 -v -run TestProbeReplayBrokenByPrefixChange ./internal/service`
```
replay after allowed_prefixes change: status=400 code=disallowed_prefix
```

**Recommended direction**
Perform the idempotency lookup using only canonical syntactic normalization (trim purpose, normalize phone) before applying mutable policy checks such as `AllowedByPrefixes`; once an existing request matches `(app, key, fingerprint)`, return its stored outcome independent of later settings changes (or explicitly document that policy changes invalidate replay).

---

## EGM-POOL-08 — P3 — SUSPECTED (code trace) — Lost commit frame / server restart: accepted or committed local job never resynced; `202 pending` stuck until TTL expiry with no SMS

**Files**
- `internal/pool/manager.go:358-538` (dispatch: after `hub.Send(commit)==true`, timeout/disconnect returns `OutcomePending` without reassign; waiter removed after resultTimeout 12 s)
- `internal/pool/manager.go:206-212,640-668` (`handleUnrouted` ignores `job_accept`/`job_reject`; only processes Started/Sent/Failed for attempt IDs present in DB; no re-commit path)
- Android `WorkerService.kt:346-358` (`handleSocketOpen`: sends hello, starts heartbeat, calls `replayRecent`)
- Android `WorkerService.kt:503-520` (`replayRecent`: only `jobStore.listReplayable`)
- Android `JobStore.kt:205-217` (`listReplayable` selects only `state IN ('sent','delivered','failed')`)
- Android `WorkerService.kt:483-495` (`recoverCommittedJobs` only runs in `onCreate`, not on reconnect)
- Android `Wire.kt:31-57` (`jobEvents` emits nothing for `accepted`/`committed` state)
- Docs: `internal/pool/README.md:26-28`; `docs/design/opencuotp-v1.md:86-91`; `README.md:54-55` (worker "reintenta y reconcilia por attempt_id al reconectar")

**Impact**
If the `job_commit` frame is queued successfully in `Hub.Send` (`true`) but the socket dies before the worker receives it, or the server restarts/crashes after commit queued and before a terminal worker event:
- Worker local state is `accepted` (or `committed` with process death before `markSending`); it has no terminal state, and `Wire.jobEvents`/`replayRecent` never emit anything for it on reconnect.
- Server dispatch times out after 12 s → `202 pending`, waiter removed; no other SIM gets the job (intentional no-reassign after commit queued). Job remains `queued`, OTP `pending` until TTL expiry (default 300 s, up to 3600 s), then `ExpireStale` fails it (`failed`/`dispatch/expired`), so the API reports `pending`→`failed` and no SMS is ever sent despite healthy workers.
- If the worker died with local state `committed`, `onCreate` recovery sends it (unless clock issues/expiry); if it stays alive in `accepted`, nothing recovers it.

This is consistent with the documented at-most-once safety choice ("after commit ambiguous → pending, do not reassign"), but the worker-side "reconcile on reconnect" claim does not cover accepted/uncommitted jobs and the client has no fast failure signal (only TTL expiry). Suspected because commit-frame loss/server-restart timing was not reproduced on a device; logic is directly from code.

**Recommended direction**
Either (a) worker re-announces still-`accepted`/never-started attempts on reconnect and server can safely re-send `job_commit` for an attempt whose job is still queued and attempt not started (at-most-once preserved because the worker never received commit), or (b) explicitly document that ambiguous post-commit loss is failed at TTL and make `GetRequestStatus`/timeout semantics clear to clients; ensure `committed` recovery runs on reconnect as well as startup if socket drop could leave state `committed`.

---

## EGM-POOL-09 — P3 — SUSPECTED (code trace) — Android startup recovery compares expiry with phone wall clock before server offset is known

**Files**
- Android `WorkerService.kt:90-91` (`serverOffsetMs` initialized 0), `:274` (`serverNowMs() = System.currentTimeMillis() + serverOffsetMs`)
- `WorkerService.kt:110-131` (`onCreate` immediately launches `sweepStaleSending`, `prune`, `recoverCommittedJobs` in IO coroutine)
- `WorkerService.kt:133-143` (`onStartCommand` starts connection only after `onCreate`; `ensureConnection` called here)
- `WorkerService.kt:346-358,391-404` (`serverOffsetMs` set on `welcome`/`config`/`heartbeat_ack`)
- `WorkerService.kt:483-495` (`recoverCommittedJobs` uses `serverNowMs()`; expired branch marks local failed and does not `pushJobState` immediately — relies on later `replayRecent`)

**Impact**
The prior review fix ("expiry checks use `server_time` via `serverOffsetMs`") does not cover startup recovery: `recoverCommittedJobs()` runs in `onCreate` before the WebSocket connects and before any `welcome`/`config`/`heartbeat_ack` updates `serverOffsetMs`, so `serverNowMs()` equals the phone's raw wall clock. With phone clock skew:
- Phone clock ahead of server: a recovered committed job still within server TTL is marked local `failed/expired` and never sent; once connected, `replayRecent` reports `job_failed "expired"` to the server, which calls `MarkJobFailedDispatch` and marks the OTP `failed` **early** even though server-side expiry has not passed (user gets no SMS, client gets 503/202/failed).
- Phone clock behind server: a job that is already expired server-side is sent by `recoverCommittedJobs`; server `ExpireStale`/rejection paths then race with the SMS (see EGM-POOL-02), potentially leaving a delivered code whose OTP is failed.
- The expiry-marked recovery branch also does not call `pushJobState`/`jobEvents` immediately (unlike other recovery branches), so server notification waits until reconnect/replay; with clock skew the server receives an early "expired" failure.

Suspected because it requires device clock skew and was verified by source trace, not a device run.

**Recommended direction**
Defer expiry decisions in `recoverCommittedJobs` until `serverOffsetMs` is established (run after welcome/config or persist last known server time), or don't convert committed jobs to failed based solely on local clock; push state consistently when marking expired.

---

## Checked and clean (no material issue found in this pass)

- **Handshake happy path / failover**: offer→accept→commit→started→sent works; reject and accept-timeout fail over excluding the failed SIM; disconnect during offer fails over; early-buffered `job_sent` drain (`drainBufferedEvents`) reconciles; after ambiguous commit, server does not reassign (verified in `pool_test.go` and code paths except post-commit `job_failed` nuance in EGM-POOL-05).
- **Handshake reservation release**: all dispatch exit paths call `release` (create-attempt error, send-offer failure, reject/timeout/expired, commit-send failure, sent, failed, ambiguous) — verified by code walk.
- **Delivery reconciliation**: receipt before SENT (`job_delivered` and `job_delivery_failed`) is preserved on attempt and applied by `markSent`/`reconcileStoredDelivery`; codes `-1`/`0` classified as delivered in both Android and Go; delivery failure keeps `sent_at` and cost; duplicate receipts/apply races are idempotent through conditional `MarkJob*` updates. `applyDelivery` retries 2 s and stored code covers later `markSent`.
- **Idempotency core**: `sendMu` + pre/post-lock replay prevents duplicate SMS for concurrent/retried same-key requests in one process; same key with different phone/purpose returns 409; replay never calls dispatcher (`service_test.go` + code).
- **Quotas/budgets app/global**: `UsageInRange` counts sent-in-day + queued jobs under `sendMu`; budget reservation uses `MaxEffectiveSMSCost` (max across global + SIM overrides); failed dispatch frees app/global capacity; cost snapshot at SENT uses `EffectiveSMSCost`; rounding 4 decimals.
- **Recipient protections except failed-dispatch accounting**: cooldown and recipient daily count are computed under `sendMu`, so concurrent sends to same phone cannot bypass; timezone day bounds use configured location (DST-safe `AddDate(0,0,1)`).
- **SIM/device selection for active dispatches**: tier ordering titular→pool→other app only if `AllowCrossAppFallback`; eligibility checks active/present/number/daily_limit/device active+online/inflight/min interval; utilization tie-break; `titular_app_id` uniqueness/transfer semantics; `SimUsageForRange` grouped by SIM; min interval uses max(last sent, last reserved).
- **Verify semantics**: constant-time HMAC compare; idempotent verified; lock at max attempts and ciphertext cleared; expired→410; failed→409; wrong code returns attempts_remaining; cross-app `request_not_found`; already-verified returns success regardless of expiry.
- **Status endpoint**: app-scoped; reflects pending OTP expired before ticker; `send_status` mapping (`queued|sent|delivered|failed`); 404/405 route boundaries; error JSON shape/extras (`retry_after_seconds`, `attempts_remaining`, `failure_code`); strict `decodeJSON` EOF/unknown-field handling.
- **Worker WS/pairing/telemetry**: pairing code atomic single-use via conditional `UPDATE`; token hash rotation; old socket disconnect on pairing/revoke; revoked WS rejected 401/403; paused device can connect but is excluded from selection; hello/heartbeat telemetry update; heartbeat without `sims` does not mark SIMs absent; both slots reconciled on reports; stale socket close after `offlineAfter`; one active client per device (new replaces old; old unregister does not trigger spurious disconnect).
- **Delivery receipt parsing/status**: `job_started` idempotent; `MarkAttemptSent`/`MarkJobSent` conditional/idempotent; `MarkJobDeliveryFailed` preserves sent/cost; metrics `Sent`/`Delivered`/`DeliveryFailed`/`Unconfirmed` and per-SIM metrics align with timestamps.
- **Android wire replay basics**: terminal states emit full `started→sent→(delivery)` prefix; delivery-before-SENT replay emits SENT prefix with `sentCode ?: 0`; `markDeliveryFailed` accepts `sending`; `JobStore` keyed by attempt ID prevents cross-failover overwrite; prune windows (1 h accepted, 7 d terminal) documented; `handleOffer` rejects expired offers with `job_reject`; `handleCommit` checks expiry and transitions accepted→committed only once.
- **Health/overview**: `/healthz` counts hub sockets; overview/device live partials use real usage/settings (existing web E2E covers); paused devices remain connected by design.
- **Existing test suite**: baseline `go test -count=1 ./internal/pool ./internal/service ./web` green (plus full `./...` per brief; Windows cleanup exit code artifact only).

## Limitations / notes
- No Android device/emulator runs were performed (no device access, no SMS, no production); Android-side findings EGM-POOL-05/08/09 rest on source trace plus server-side reproduction for 05.
- Instrumented hook in temp copy only widens the real race window for EGM-POOL-03; uninstrumented loop hit 0/200000 due to the narrow window, so production frequency is low but consequence is lost reconciliation.
- No repo files were modified; no git commits were made. `git status` in the repo shows only untracked `docs/audits/` which pre-existed this session's work (not touched).
