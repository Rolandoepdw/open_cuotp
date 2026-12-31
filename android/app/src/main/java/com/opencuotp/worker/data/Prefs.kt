package com.opencuotp.worker.data

import android.content.Context
import android.content.SharedPreferences

/** Local persistent configuration of the worker. Token stays in app-private storage. */
class Prefs(context: Context) {
    private val sp: SharedPreferences =
        context.applicationContext.getSharedPreferences("opencuotp_worker", Context.MODE_PRIVATE)

    var serverUrl: String
        get() = sp.getString("server_url", "") ?: ""
        set(value) = sp.edit().putString("server_url", value).apply()

    var wsUrl: String
        get() = sp.getString("ws_url", "") ?: ""
        set(value) = sp.edit().putString("ws_url", value).apply()

    var deviceToken: String
        get() = sp.getString("device_token", "") ?: ""
        set(value) = sp.edit().putString("device_token", value).apply()

    var deviceId: Long
        get() = sp.getLong("device_id", 0L)
        set(value) = sp.edit().putLong("device_id", value).apply()

    var deviceName: String
        get() = sp.getString("device_name", "") ?: ""
        set(value) = sp.edit().putString("device_name", value).apply()

    var heartbeatMs: Long
        get() = sp.getLong("heartbeat_ms", 15_000L).coerceIn(5_000L, 120_000L)
        set(value) = sp.edit().putLong("heartbeat_ms", value.coerceIn(5_000L, 120_000L)).apply()

    /** Whether the background service should stay running while a device is paired. */
    var workerEnabled: Boolean
        get() = sp.getBoolean("worker_enabled", true)
        set(value) = sp.edit().putBoolean("worker_enabled", value).apply()

    val paired: Boolean
        get() = deviceToken.isNotEmpty() && wsUrl.isNotEmpty()

    fun savePairing(server: String, ws: String, token: String, id: Long, name: String, heartbeatMs: Long) {
        sp.edit()
            .putString("server_url", server)
            .putString("ws_url", ws)
            .putString("device_token", token)
            .putLong("device_id", id)
            .putString("device_name", name)
            .putLong("heartbeat_ms", heartbeatMs.coerceIn(5_000L, 120_000L))
            .putBoolean("worker_enabled", true)
            .apply()
    }

    fun clearPairing() {
        sp.edit()
            .remove("ws_url")
            .remove("device_token")
            .remove("device_id")
            .remove("device_name")
            .apply()
    }
}
