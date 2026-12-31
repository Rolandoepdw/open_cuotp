package com.opencuotp.worker.data

import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper

/** A job as persisted on the phone so results survive socket drops and restarts. */
data class LocalJob(
    val attemptId: String,
    val jobId: String,
    val phone: String,
    val body: String,
    val slot: Int,
    val expiresAt: Long,
    val state: String, // accepted | committed | sending | sent | delivered | failed
    val sentCode: Int?,
    val deliveryCode: Int?,
    val error: String?,
    val synced: Boolean,
    val updatedAt: Long,
)

/**
 * Append-only-ish local job table. Keyed by attemptId because the server may
 * retry the same job on another SIM (new attempt) after a timeout or reject.
 */
class JobStore(context: Context) :
    SQLiteOpenHelper(context.applicationContext, "worker_jobs.db", null, 1) {

    init {
        setWriteAheadLoggingEnabled(true)
    }

    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL(
            """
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
                synced INTEGER NOT NULL DEFAULT 0,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL
            )
            """.trimIndent()
        )
        db.execSQL("CREATE INDEX idx_jobs_state ON jobs(state)")
        db.execSQL("CREATE INDEX idx_jobs_updated ON jobs(updated_at)")
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
        // v1: no migrations yet.
    }

    private fun cursorToJob(c: Cursor): LocalJob {
        fun nullableInt(index: Int): Int? = if (c.isNull(index)) null else c.getInt(index)
        return LocalJob(
            attemptId = c.getString(0),
            jobId = c.getString(1),
            phone = c.getString(2),
            body = c.getString(3),
            slot = c.getInt(4),
            expiresAt = c.getLong(5),
            state = c.getString(6),
            sentCode = nullableInt(7),
            deliveryCode = nullableInt(8),
            error = if (c.isNull(9)) null else c.getString(9),
            synced = c.getInt(10) != 0,
            updatedAt = c.getLong(12),
        )
    }

    private val columns =
        "attempt_id, job_id, phone, body, slot, expires_at, state, sent_code, delivery_code, error, synced, created_at, updated_at"

    @Synchronized
    fun get(attemptId: String): LocalJob? {
        readableDatabase.query("jobs", columns.split(", ").toTypedArray(), "attempt_id = ?", arrayOf(attemptId), null, null, null).use { c ->
            return if (c.moveToFirst()) cursorToJob(c) else null
        }
    }

    @Synchronized
    fun insertAccepted(jobId: String, attemptId: String, phone: String, body: String, slot: Int, expiresAt: Long): LocalJob {
        val now = System.currentTimeMillis()
        val values = ContentValues().apply {
            put("attempt_id", attemptId)
            put("job_id", jobId)
            put("phone", phone)
            put("body", body)
            put("slot", slot)
            put("expires_at", expiresAt)
            put("state", "accepted")
            put("synced", 1)
            put("created_at", now)
            put("updated_at", now)
        }
        writableDatabase.insertWithOnConflict("jobs", null, values, SQLiteDatabase.CONFLICT_IGNORE)
        return get(attemptId) ?: error("job insert failed")
    }

    /** Returns true only when this call moved the job accepted → committed. */
    @Synchronized
    fun transitionAcceptedToCommitted(attemptId: String): Boolean {
        val values = ContentValues().apply {
            put("state", "committed")
            put("updated_at", System.currentTimeMillis())
        }
        val rows = writableDatabase.update("jobs", values, "attempt_id = ? AND state = 'accepted'", arrayOf(attemptId))
        return rows > 0
    }

    @Synchronized
    fun markSending(attemptId: String): Boolean {
        val values = ContentValues().apply {
            put("state", "sending")
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update("jobs", values, "attempt_id = ? AND state = 'committed'", arrayOf(attemptId)) > 0
    }

    @Synchronized
    fun markSent(attemptId: String, sentCode: Int): Boolean {
        val values = ContentValues().apply {
            put("state", "sent")
            put("sent_code", sentCode)
            put("synced", 0)
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update(
            "jobs", values, "attempt_id = ? AND state IN ('committed','sending')", arrayOf(attemptId)
        ) > 0
    }

    @Synchronized
    fun markFailed(attemptId: String, error: String): Boolean {
        val values = ContentValues().apply {
            put("state", "failed")
            put("error", error)
            put("synced", 0)
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update(
            "jobs", values, "attempt_id = ? AND state IN ('accepted','committed','sending')", arrayOf(attemptId)
        ) > 0
    }

    @Synchronized
    fun markDelivered(attemptId: String, deliveryCode: Int): Boolean {
        val values = ContentValues().apply {
            put("state", "delivered")
            put("delivery_code", deliveryCode)
            put("synced", 0)
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update(
            "jobs", values, "attempt_id = ? AND state IN ('sending','sent','delivered')", arrayOf(attemptId)
        ) > 0
    }

    @Synchronized
    fun markDeliveryFailed(attemptId: String, deliveryCode: Int): Boolean {
        val values = ContentValues().apply {
            put("state", "failed")
            put("delivery_code", deliveryCode)
            put("error", "delivery_failed_$deliveryCode")
            put("synced", 0)
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update(
            "jobs", values, "attempt_id = ? AND state IN ('sending','sent')", arrayOf(attemptId)
        ) > 0
    }

    @Synchronized
    fun markSynced(attemptId: String) {
        val values = ContentValues().apply { put("synced", 1) }
        writableDatabase.update("jobs", values, "attempt_id = ?", arrayOf(attemptId))
    }

    /** Jobs in committed state whose process died before SmsManager was called. */
    @Synchronized
    fun listCommitted(): List<LocalJob> {
        val out = ArrayList<LocalJob>()
        readableDatabase.query("jobs", columns.split(", ").toTypedArray(), "state = 'committed'", null, null, null, "updated_at ASC").use { c ->
            while (c.moveToNext()) out.add(cursorToJob(c))
        }
        return out
    }

    /** Terminal states not yet acknowledged/replayed to the server. */
    @Synchronized
    fun listUnsynced(limit: Int = 100): List<LocalJob> {
        val out = ArrayList<LocalJob>()
        readableDatabase.query(
            "jobs", columns.split(", ").toTypedArray(),
            "synced = 0 AND state IN ('sent','delivered','failed')", null, null, null,
            "updated_at ASC", limit.toString()
        ).use { c ->
            while (c.moveToNext()) out.add(cursorToJob(c))
        }
        return out
    }

    @Synchronized
    fun prune(now: Long = System.currentTimeMillis()) {
        // Accepted jobs never committed are useless after an hour.
        writableDatabase.delete("jobs", "state = 'accepted' AND updated_at < ?", arrayOf((now - 3_600_000L).toString()))
        // Synced terminal jobs older than 7 days can go.
        writableDatabase.delete(
            "jobs",
            "synced = 1 AND state IN ('sent','delivered','failed') AND updated_at < ?",
            arrayOf((now - 7L * 24 * 3_600_000L).toString())
        )
    }
}
