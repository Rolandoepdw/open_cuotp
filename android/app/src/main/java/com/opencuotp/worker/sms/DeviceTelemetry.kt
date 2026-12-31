package com.opencuotp.worker.sms

import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import android.os.Build
import android.telephony.SubscriptionInfo
import android.telephony.SubscriptionManager
import android.telephony.TelephonyManager
import org.json.JSONArray
import org.json.JSONObject

/** Reads battery and dual-SIM state to report to the server. */
object DeviceTelemetry {

    data class SimSlot(val slot: Int, val present: Boolean, val carrier: String, val signalLevel: Int)
    data class Battery(val level: Int?, val charging: Boolean)

    private fun subscriptions(context: Context): List<SubscriptionInfo> {
        val sm = context.getSystemService(Context.TELEPHONY_SUBSCRIPTION_SERVICE) as? SubscriptionManager
            ?: return emptyList()
        return try {
            @Suppress("MissingPermission")
            sm.activeSubscriptionInfoList ?: emptyList()
        } catch (_: SecurityException) {
            emptyList()
        } catch (_: Exception) {
            emptyList()
        }
    }

    private fun signalLevel(context: Context, subId: Int): Int {
        return try {
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as? TelephonyManager ?: return 0
            val perSub = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) tm.createForSubscriptionId(subId) else tm
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                perSub.signalStrength?.level?.coerceIn(0, 4) ?: 0
            } else {
                0
            }
        } catch (_: SecurityException) {
            0
        } catch (_: Exception) {
            0
        }
    }

    /** Always returns slots 0 and 1 so the server can reconcile both slots. */
    fun simSlots(context: Context): List<SimSlot> {
        val subs = subscriptions(context)
        val bySlot = subs.associateBy { it.simSlotIndex }
        return (0..1).map { slot ->
            val info = bySlot[slot]
            if (info == null) {
                SimSlot(slot, false, "", 0)
            } else {
                val carrier = try {
                    info.carrierName?.toString()?.trim().orEmpty()
                } catch (_: Exception) {
                    ""
                }
                SimSlot(slot, true, carrier, signalLevel(context, info.subscriptionId))
            }
        }
    }

    fun battery(context: Context): Battery {
        val bm = context.getSystemService(Context.BATTERY_SERVICE) as? BatteryManager
        var level: Int? = null
        var charging = false
        if (bm != null) {
            val cap = bm.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY)
            if (cap in 0..100) level = cap
            charging = bm.isCharging
        }
        if (level == null || level == 0) {
            try {
                val sticky = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
                if (sticky != null) {
                    val raw = sticky.getIntExtra(BatteryManager.EXTRA_LEVEL, -1)
                    val scale = sticky.getIntExtra(BatteryManager.EXTRA_SCALE, 100).coerceAtLeast(1)
                    if (raw >= 0) level = (raw * 100 / scale).coerceIn(0, 100)
                    val status = sticky.getIntExtra(BatteryManager.EXTRA_STATUS, -1)
                    charging = status == BatteryManager.BATTERY_STATUS_CHARGING || status == BatteryManager.BATTERY_STATUS_FULL
                }
            } catch (_: Exception) {
                // keep defaults
            }
        }
        return Battery(level, charging)
    }

    private fun simsJson(slots: List<SimSlot>): JSONArray {
        val arr = JSONArray()
        for (s in slots) {
            arr.put(
                JSONObject()
                    .put("slot", s.slot)
                    .put("present", s.present)
                    .put("carrier", s.carrier)
                    .put("signal_level", s.signalLevel)
            )
        }
        return arr
    }

    fun hello(context: Context, appVersion: String): JSONObject {
        val b = battery(context)
        val obj = JSONObject()
            .put("type", "hello")
            .put("app_version", appVersion)
            .put("android_version", Build.VERSION.RELEASE ?: "")
            .put("model", Build.MODEL ?: "")
            .put("is_charging", b.charging)
            .put("sims", simsJson(simSlots(context)))
        if (b.level != null) obj.put("battery_level", b.level)
        return obj
    }

    fun heartbeat(context: Context): JSONObject {
        val b = battery(context)
        val obj = JSONObject()
            .put("type", "heartbeat")
            .put("is_charging", b.charging)
            .put("sims", simsJson(simSlots(context)))
        if (b.level != null) obj.put("battery_level", b.level)
        return obj
    }
}
