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
    val updatedAt: Long,
)

/**
 * Local job table. Keyed by attemptId because the server may retry the same
 * job on another SIM (new attempt) after a timeout or reject.
 *
 * Stored in device-protected storage so the service and SMS receipts keep
 * working when started before the first unlock after a reboot.
 */
class JobStore(context: Context) :
    SQLiteOpenHelper(
        context.applicationContext.createDeviceProtectedStorageContext(),
        "worker_jobs.db",
        null,
        1
    ) {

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

    private val columns =
        arrayOf("attempt_id", "job_id", "phone", "body", "slot", "expires_at", "state", "sent_code", "delivery_code", "error", "updated_at")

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
            updatedAt = c.getLong(10),
        )
    }

    @Synchronized
    fun get(attemptId: String): LocalJob? {
        readableDatabase.query("jobs", columns, "attempt_id = ?", arrayOf(attemptId), null, null, null).use { c ->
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
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update(
            "jobs", values, "attempt_id = ? AND state IN ('sending','sent','delivered')", arrayOf(attemptId)
        ) > 0
    }

    /** Accepts a failure receipt even if SENT has not been processed yet. */
    @Synchronized
    fun markDeliveryFailed(attemptId: String, deliveryCode: Int): Boolean {
        val values = ContentValues().apply {
            put("state", "failed")
            put("delivery_code", deliveryCode)
            put("error", "delivery_failed_$deliveryCode")
            put("updated_at", System.currentTimeMillis())
        }
        return writableDatabase.update(
            "jobs", values, "attempt_id = ? AND state IN ('sending','sent')", arrayOf(attemptId)
        ) > 0
    }

    /** Jobs in committed state whose process died before SmsManager was called. */
    @Synchronized
    fun listCommitted(): List<LocalJob> {
        val out = ArrayList<LocalJob>()
        readableDatabase.query("jobs", columns, "state = 'committed'", null, null, null, "updated_at ASC").use { c ->
            while (c.moveToNext()) out.add(cursorToJob(c))
        }
        return out
    }

    /** Rows stuck in `sending` since before cutoffMs (process died mid-send). */
    @Synchronized
    fun listStaleSending(cutoffMs: Long): List<LocalJob> {
        val out = ArrayList<LocalJob>()
        readableDatabase.query("jobs", columns, "state = 'sending' AND updated_at < ?", arrayOf(cutoffMs.toString()), null, null, "updated_at ASC").use { c ->
            while (c.moveToNext()) out.add(cursorToJob(c))
        }
        return out
    }

    /** Terminal states updated since sinceMs, oldest first. Replayed on every reconnect. */
    @Synchronized
    fun listReplayable(sinceMs: Long, limit: Int = 500): List<LocalJob> {
        val out = ArrayList<LocalJob>()
        readableDatabase.query(
            "jobs", columns,
            "state IN ('sent','delivered','failed') AND updated_at >= ?", arrayOf(sinceMs.toString()), null, null,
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
        // Terminal rows are replayed on reconnects for 24h; keep a week locally.
        writableDatabase.delete(
            "jobs",
            "state IN ('sent','delivered','failed') AND updated_at < ?",
            arrayOf((now - 7L * 24 * 3_600_000L).toString())
        )
    }
}
