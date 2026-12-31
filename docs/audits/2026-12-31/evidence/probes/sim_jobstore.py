"""Faithful simulation of JobStore.kt SQL transitions + Wire.jobEvents ordering.

Uses the same SQL predicates as android/app/src/main/java/com/opencuotp/worker/data/JobStore.kt
and the same event-selection logic as net/Wire.kt.
"""
import sqlite3
import json

DDL = """
CREATE TABLE jobs (
    attempt_id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL,
    phone TEXT NOT NULL,
    body TEXT NOT NULL,
    slot INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    state TEXT NOT NULL,
    sent_code INTEGER,
    delivery_code INTEGER,
    error TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX idx_jobs_state ON jobs(state);
CREATE INDEX idx_jobs_updated ON jobs(updated_at);
"""


class JobStore:
    def __init__(self):
        self.db = sqlite3.connect(":memory:")
        self.db.executescript(DDL)

    def insert_accepted(self, job_id, attempt_id, now):
        self.db.execute(
            """INSERT OR IGNORE INTO jobs (attempt_id, job_id, phone, body, slot, expires_at, state, created_at, updated_at)
               VALUES (?, ?, '+5355551234', 'body', 0, 0, 'accepted', ?, ?)""",
            (attempt_id, job_id, now, now),
        )
        self.db.commit()

    # --- exact predicates from JobStore.kt ---
    def transition_accepted_to_committed(self, attempt_id, now):
        cur = self.db.execute(
            "UPDATE jobs SET state='committed', updated_at=? WHERE attempt_id=? AND state='accepted'",
            (now, attempt_id),
        )
        self.db.commit()
        return cur.rowcount > 0

    def mark_sending(self, attempt_id, now):
        cur = self.db.execute(
            "UPDATE jobs SET state='sending', updated_at=? WHERE attempt_id=? AND state='committed'",
            (now, attempt_id),
        )
        self.db.commit()
        return cur.rowcount > 0

    def mark_sent(self, attempt_id, sent_code, now):
        cur = self.db.execute(
            """UPDATE jobs SET state='sent', sent_code=?, updated_at=?
               WHERE attempt_id=? AND state IN ('committed','sending')""",
            (sent_code, now, attempt_id),
        )
        self.db.commit()
        return cur.rowcount > 0

    def mark_failed(self, attempt_id, error, now):
        cur = self.db.execute(
            """UPDATE jobs SET state='failed', error=?, updated_at=?
               WHERE attempt_id=? AND state IN ('accepted','committed','sending')""",
            (error, now, attempt_id),
        )
        self.db.commit()
        return cur.rowcount > 0

    def mark_delivered(self, attempt_id, delivery_code, now):
        cur = self.db.execute(
            """UPDATE jobs SET state='delivered', delivery_code=?, updated_at=?
               WHERE attempt_id=? AND state IN ('sending','sent','delivered')""",
            (delivery_code, now, attempt_id),
        )
        self.db.commit()
        return cur.rowcount > 0

    def mark_delivery_failed(self, attempt_id, delivery_code, now):
        cur = self.db.execute(
            """UPDATE jobs SET state='failed', delivery_code=?, error=?, updated_at=?
               WHERE attempt_id=? AND state IN ('sending','sent')""",
            (delivery_code, f"delivery_failed_{delivery_code}", now, attempt_id),
        )
        self.db.commit()
        return cur.rowcount > 0

    def get(self, attempt_id):
        row = self.db.execute(
            """SELECT attempt_id, job_id, state, sent_code, delivery_code, error, updated_at
               FROM jobs WHERE attempt_id=?""",
            (attempt_id,),
        ).fetchone()
        if not row:
            return None
        return dict(zip(["attempt_id", "job_id", "state", "sent_code", "delivery_code", "error", "updated_at"], row))

    def list_replayable(self, since_ms, limit=500):
        cur = self.db.execute(
            """SELECT attempt_id FROM jobs
               WHERE state IN ('sent','delivered','failed') AND updated_at >= ?
               ORDER BY updated_at ASC LIMIT ?""",
            (str(since_ms), limit),
        )
        return [r[0] for r in cur.fetchall()]


def wire_job_events(job):
    """Mirror of Wire.jobEvents(LocalJob)."""
    events = []
    state = job["state"]
    base = {"job_id": job["job_id"], "attempt_id": job["attempt_id"]}
    started = {"type": "job_started", **base}
    sent = {"type": "job_sent", **base, "result_code": job["sent_code"] if job["sent_code"] is not None else 0}
    delivered = {"type": "job_delivered", **base, "receipt_code": job["delivery_code"] if job["delivery_code"] is not None else 0}
    delivery_failed = {"type": "job_delivery_failed", **base, "receipt_code": job["delivery_code"] if job["delivery_code"] is not None else -1}
    failed = {"type": "job_failed", **base, "reason": job["error"] or "send_failed"}
    if state == "sent":
        events += [started, sent]
    elif state == "delivered":
        events += [started, sent, delivered]
    elif state == "failed":
        if job["sent_code"] is not None or job["delivery_code"] is not None:
            events += [started, sent, delivery_failed]
        else:
            events += [failed]
    return [json.dumps(e) for e in events]


def scenario(name, steps):
    s = JobStore()
    s.insert_accepted("job1", "att1", 1000)
    assert s.transition_accepted_to_committed("att1", 1100)
    assert s.mark_sending("att1", 1200)
    results = []
    for label, fn in steps:
        results.append(f"{label}={fn(s)}")
    job = s.get("att1")
    print(f"\n== {name} ==")
    print("  " + ", ".join(results))
    print("  final row:", job)
    print("  Wire.jobEvents:")
    for ev in wire_job_events(job):
        print("   ", ev)


# 1. Normal order: SENT (-1) then DELIVERED (-1)
scenario("normal SENT->DELIVERED", [
    ("markSent(-1)", lambda s: s.mark_sent("att1", -1, 2000)),
    ("markDelivered(-1)", lambda s: s.mark_delivered("att1", -1, 3000)),
])

# 2. DELIVERED success arrives before SENT (observed on Redmi 8, printed as raw -1/-1)
scenario("DELIVERED(-1) before SENT(-1)", [
    ("markDelivered(-1)", lambda s: s.mark_delivered("att1", -1, 2000)),
    ("markSent(-1)", lambda s: s.mark_sent("att1", -1, 3000)),
])

# 3. DELIVERY_FAILED(64) arrives before SENT OK (-1)
scenario("DELIVERY_FAILED(64) before SENT(-1)", [
    ("markDeliveryFailed(64)", lambda s: s.mark_delivery_failed("att1", 64, 2000)),
    ("markSent(-1)", lambda s: s.mark_sent("att1", -1, 3000)),
])

# 4. DELIVERED success arrives before SENT failure (e.g. SENT code 3 = ERROR_GENERIC_FAILURE)
scenario("DELIVERED(-1) before SENT failure(3)", [
    ("markDelivered(-1)", lambda s: s.mark_delivered("att1", -1, 2000)),
    ("markFailed('sent_result_3')", lambda s: s.mark_failed("att1", "sent_result_3", 3000)),
])

# 5. SENT failure then markSent -> correctly rejected; markDelivered rejected
scenario("SENT failure(3) then DELIVERED(-1)", [
    ("markFailed('sent_result_3')", lambda s: s.mark_failed("att1", "sent_result_3", 2000)),
    ("markDelivered(-1)", lambda s: s.mark_delivered("att1", -1, 3000)),
])

# 6. Replay LIMIT 500 oldest-first starvation
print("\n== listReplayable LIMIT 500, 501 terminal rows in 24h ==")
s = JobStore()
base = 1_000_000
for i in range(501):
    aid = f"att{i:03d}"
    s.insert_accepted(f"job{i}", aid, base + i)
    s.transition_accepted_to_committed(aid, base + i)
    s.mark_sending(aid, base + i)
    s.mark_sent(aid, -1, base + i)  # updated_at = base+i, all "terminal"
since = base - 10
rows = s.list_replayable(since, 500)
print("  total terminal rows in window:", 501)
print("  replayed count:", len(rows))
print("  newest row included?", "att500" in rows)
print("  oldest row included?", "att000" in rows)
print("  omitted rows:", [f"att{i:03d}" for i in range(501) if f"att{i:03d}" not in rows])

# 7. Text-bound parameter affinity check for since/limit queries
print("\n== SQLite affinity check (TEXT bind for INTEGER column) ==")
s = JobStore()
s.insert_accepted("j", "a", 5000)
s.transition_accepted_to_committed("a", 5000)
s.mark_sending("a", 5000)
s.mark_sent("a", -1, 5000)
print("  list_replayable(since=4999) ->", s.list_replayable(4999, 10))
print("  list_replayable(since=5001) ->", s.list_replayable(5001, 10))
