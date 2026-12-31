package com.opencuotp.worker.sms

import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import com.opencuotp.worker.data.JobStore
import com.opencuotp.worker.service.WorkerLog
import com.opencuotp.worker.service.WorkerService

/** Receives SmsManager SENT and DELIVERED broadcasts and persists + reports them. */
class SmsStatusReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent) {
        val attemptId = intent.getStringExtra(SmsSender.EXTRA_ATTEMPT_ID) ?: return
        val action = intent.action ?: return
        val rawCode = resultCode
        val store = JobStore(context)
        var changed = false
        var label = ""
        try {
            when (action) {
                SmsSender.ACTION_SMS_SENT -> {
                    val ok = rawCode == Activity.RESULT_OK || rawCode == 0
                    if (ok) {
                        changed = store.markSent(attemptId, rawCode)
                        label = "SMS aceptado por la red (SENT $rawCode)"
                    } else {
                        changed = store.markFailed(attemptId, "sent_result_$rawCode")
                        label = "Fallo al enviar SMS (SENT $rawCode)"
                    }
                }
                SmsSender.ACTION_SMS_DELIVERED -> {
                    val ok = rawCode == Activity.RESULT_OK || rawCode == 0
                    if (ok) {
                        changed = store.markDelivered(attemptId, rawCode)
                        label = "SMS entregado (DELIVERED $rawCode)"
                    } else {
                        changed = store.markDeliveryFailed(attemptId, rawCode)
                        label = "Entrega fallida (DELIVERED $rawCode)"
                    }
                }
            }
        } catch (e: Exception) {
            WorkerLog.add("Error guardando estado SMS: ${e.message}")
        } finally {
            store.close()
        }
        if (changed) {
            WorkerLog.add(label)
            WorkerLog.updateLastSend(label)
            // Persisted state is synced on next reconnect even if service is dead.
            WorkerService.onLocalJobChanged(attemptId)
            WorkerService.ensureRunning(context)
        }
    }
}

