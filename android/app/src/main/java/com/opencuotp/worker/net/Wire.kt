package com.opencuotp.worker.net

import android.content.Context
import com.opencuotp.worker.data.LocalJob
import com.opencuotp.worker.sms.DeviceTelemetry
import org.json.JSONObject

/** Builds worker → server JSON frames. */
object Wire {
    fun hello(context: Context, appVersion: String): String =
        DeviceTelemetry.hello(context, appVersion).toString()

    fun heartbeat(context: Context): String =
        DeviceTelemetry.heartbeat(context).toString()

    fun jobStarted(jobId: String, attemptId: String): String =
        JSONObject().put("type", "job_started").put("job_id", jobId).put("attempt_id", attemptId).toString()

    fun jobAccept(jobId: String, attemptId: String): String =
        JSONObject().put("type", "job_accept").put("job_id", jobId).put("attempt_id", attemptId).toString()

    fun jobReject(jobId: String, attemptId: String, reason: String): String =
        JSONObject().put("type", "job_reject").put("job_id", jobId).put("attempt_id", attemptId)
            .put("reason", reason).toString()

    /**
     * Events that let the server reconstruct the job outcome. Emitting the
     * whole prefix (started → sent → receipt) is intentional: every server
     * handler is idempotent, so replays after reconnects cannot duplicate an SMS.
     */
    fun jobEvents(job: LocalJob): List<String> {
        val events = ArrayList<String>(4)
        when (job.state) {
            "sent" -> {
                events += started(job)
                events += sent(job)
            }
            "delivered" -> {
                events += started(job)
                events += sent(job)
                events += delivered(job)
            }
            "failed" -> {
                // A delivery receipt (success or failure) can arrive before the
                // SENT broadcast is processed; a delivery code proves the SMS
                // left the phone, so replay the SENT prefix (with the raw
                // recorded code when available) before the delivery event.
                if (job.deliveryCode != null) {
                    events += started(job)
                    events += sent(job)
                    events += deliveryFailed(job)
                } else {
                    events += failed(job, job.error ?: "send_failed")
                }
            }
        }
        return events
    }

    private fun base(type: String, job: LocalJob): JSONObject =
        JSONObject().put("type", type).put("job_id", job.jobId).put("attempt_id", job.attemptId)

    private fun started(job: LocalJob): String = base("job_started", job).toString()
    private fun sent(job: LocalJob): String {
        // Use the recorded raw SENT code; 0 is only a legacy prefix fallback
        // for rows whose delivery receipt beat the SENT broadcast.
        val code = job.sentCode ?: 0
        return base("job_sent", job).put("result_code", code).toString()
    }
    private fun delivered(job: LocalJob): String = base("job_delivered", job).put("receipt_code", job.deliveryCode ?: 0).toString()
    private fun deliveryFailed(job: LocalJob): String =
        base("job_delivery_failed", job).put("receipt_code", job.deliveryCode ?: -1).toString()
    private fun failed(job: LocalJob, reason: String): String = base("job_failed", job).put("reason", reason).toString()
}
