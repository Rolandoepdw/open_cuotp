package com.opencuotp.worker.net

import com.opencuotp.worker.data.LocalJob
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WireTest {
    private fun job(
        state: String,
        sentCode: Int? = null,
        deliveryCode: Int? = null,
        error: String? = null,
    ) = LocalJob(
        attemptId = "att-1",
        jobId = "job-1",
        phone = "+5355550100",
        body = "code",
        slot = 0,
        expiresAt = 999,
        state = state,
        sentCode = sentCode,
        deliveryCode = deliveryCode,
        error = error,
        updatedAt = 1,
    )

    private fun parse(raw: String): JSONObject = JSONObject(raw)

    @Test
    fun sentReplaysRawResultCodeInsteadOfZero() {
        val events = Wire.jobEvents(job(state = "sent", sentCode = -1)).map(::parse)
        assertEquals(listOf("job_started", "job_sent"), events.map { it.getString("type") })
        assertEquals(-1, events[1].getInt("result_code"))
        assertEquals("att-1", events[1].getString("attempt_id"))
        assertEquals("job-1", events[1].getString("job_id"))
    }

    @Test
    fun legacySentWithoutCodeFallsBackToZero() {
        val events = Wire.jobEvents(job(state = "sent")).map(::parse)
        assertEquals(0, events[1].getInt("result_code"))
    }

    @Test
    fun deliveredEmitsPrefixWithRawCodes() {
        val events = Wire.jobEvents(job(state = "delivered", sentCode = 1, deliveryCode = -1)).map(::parse)
        assertEquals(listOf("job_started", "job_sent", "job_delivered"), events.map { it.getString("type") })
        assertEquals(1, events[1].getInt("result_code"))
        assertEquals(-1, events[2].getInt("receipt_code"))
    }

    @Test
    fun deliveryFailureThatBeatSentStillReplaysRawSentCode() {
        // AUD-30: a DELIVERED receipt can arrive before the SENT broadcast; the
        // row is failed with delivery_code set and sent_code reconciled later.
        val events = Wire.jobEvents(job(state = "failed", sentCode = -1, deliveryCode = 2)).map(::parse)
        assertEquals(listOf("job_started", "job_sent", "job_delivery_failed"), events.map { it.getString("type") })
        assertEquals(-1, events[1].getInt("result_code"))
        assertEquals(2, events[2].getInt("receipt_code"))
    }

    @Test
    fun failureBeforeSendReportsReasonAndNoSentEvent() {
        val events = Wire.jobEvents(job(state = "failed", error = "sent_result_3")).map(::parse)
        assertEquals(listOf("job_failed"), events.map { it.getString("type") })
        assertEquals("sent_result_3", events[0].getString("reason"))
        assertFalse(events.any { it.getString("type") == "job_sent" })
    }

    @Test
    fun acceptAndRejectFramesCarryProtocolFields() {
        val accept = parse(Wire.jobAccept("job-9", "att-9"))
        assertEquals("job_accept", accept.getString("type"))
        assertEquals("job-9", accept.getString("job_id"))
        assertEquals("att-9", accept.getString("attempt_id"))

        val reject = parse(Wire.jobReject("job-9", "att-9", "expired"))
        assertEquals("job_reject", reject.getString("type"))
        assertEquals("expired", reject.getString("reason"))

        val started = parse(Wire.jobStarted("job-9", "att-9"))
        assertTrue(started.has("attempt_id"))
    }
}
