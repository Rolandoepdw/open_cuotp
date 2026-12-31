package com.opencuotp.worker.sms

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.os.Build
import android.telephony.SmsManager
import android.telephony.SubscriptionManager

/** Sends one SMS through a specific SIM slot and wires the SENT/DELIVERED broadcasts. */
object SmsSender {
    const val ACTION_SMS_SENT = "com.opencuotp.worker.SMS_SENT"
    const val ACTION_SMS_DELIVERED = "com.opencuotp.worker.SMS_DELIVERED"
    const val EXTRA_ATTEMPT_ID = "attempt_id"
    const val EXTRA_JOB_ID = "job_id"

    sealed class StartResult {
        object Started : StartResult()
        data class Failed(val reason: String) : StartResult()
    }

    fun send(context: Context, attemptId: String, jobId: String, slot: Int, phone: String, body: String): StartResult {
        val sm = context.getSystemService(Context.TELEPHONY_SUBSCRIPTION_SERVICE) as? SubscriptionManager
            ?: return StartResult.Failed("subscription_manager_unavailable")
        val subs = try {
            @Suppress("MissingPermission")
            sm.activeSubscriptionInfoList ?: emptyList()
        } catch (_: SecurityException) {
            return StartResult.Failed("phone_permission")
        } catch (_: Exception) {
            return StartResult.Failed("subscription_error")
        }
        val info = subs.firstOrNull { it.simSlotIndex == slot }
            ?: return StartResult.Failed("sim_not_found")

        val sentIntent = Intent(context, SmsStatusReceiver::class.java).apply {
            action = ACTION_SMS_SENT
            putExtra(EXTRA_ATTEMPT_ID, attemptId)
            putExtra(EXTRA_JOB_ID, jobId)
        }
        val deliveredIntent = Intent(context, SmsStatusReceiver::class.java).apply {
            action = ACTION_SMS_DELIVERED
            putExtra(EXTRA_ATTEMPT_ID, attemptId)
            putExtra(EXTRA_JOB_ID, jobId)
        }
        val mutable = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
        val flags = PendingIntent.FLAG_UPDATE_CURRENT or mutable
        val reqBase = (attemptId.hashCode() * 31) and 0x3fffffff
        val sentPI = PendingIntent.getBroadcast(context, reqBase, sentIntent, flags)
        val deliveredPI = PendingIntent.getBroadcast(context, reqBase + 1, deliveredIntent, flags)

        return try {
            val sms: SmsManager = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                val base = context.getSystemService(SmsManager::class.java) ?: SmsManager.getDefault()
                base.createForSubscriptionId(info.subscriptionId)
            } else {
                @Suppress("DEPRECATION")
                SmsManager.getSmsManagerForSubscriptionId(info.subscriptionId)
            }
            sms.sendTextMessage(phone, null, body, sentPI, deliveredPI)
            StartResult.Started
        } catch (_: SecurityException) {
            StartResult.Failed("sms_permission")
        } catch (_: IllegalArgumentException) {
            StartResult.Failed("invalid_sms")
        } catch (_: Exception) {
            StartResult.Failed("send_exception")
        }
    }
}
