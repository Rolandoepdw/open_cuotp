package com.opencuotp.worker.service

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Restarts the worker foreground service after a reboot or app update when paired. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            Intent.ACTION_LOCKED_BOOT_COMPLETED,
            Intent.ACTION_BOOT_COMPLETED,
            "android.intent.action.QUICKBOOT_POWERON",
            Intent.ACTION_MY_PACKAGE_REPLACED -> {
                WorkerLog.add("Arranque o actualización: comprobando servicio")
                WorkerService.ensureRunning(context)
            }
        }
    }
}
