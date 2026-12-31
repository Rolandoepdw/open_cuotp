package com.opencuotp.worker.service

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Restarts the worker foreground service after a reboot when paired. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_BOOT_COMPLETED || intent.action == "android.intent.action.QUICKBOOT_POWERON") {
            WorkerLog.add("Arranque del teléfono: comprobando servicio")
            WorkerService.ensureRunning(context)
        }
    }
}
