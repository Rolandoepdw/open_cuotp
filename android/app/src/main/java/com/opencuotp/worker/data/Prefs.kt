package com.opencuotp.worker.data

import android.content.Context
import android.content.SharedPreferences
import java.io.File

/**
 * Local persistent configuration of the worker. Token stays in app-private storage.
 *
 * Uses device-protected storage so the boot receiver and foreground service can
 * start before the first unlock after a reboot. Pairings created by older versions
 * (credential-protected storage) are migrated once the user unlocks.
 */
class Prefs(context: Context) {
    private val app: Context = context.applicationContext
    private val sp: SharedPreferences = app
        .createDeviceProtectedStorageContext()
        .getSharedPreferences(FILE_NAME, Context.MODE_PRIVATE)

    init {
        migrateLegacyStorage()
    }

    private fun migrateLegacyStorage() {
        synchronized(migrationLock) {
            if (sp.getBoolean(KEY_MIGRATED, false) || deviceToken.isNotEmpty()) return
            val legacyFile = File(app.dataDir, "shared_prefs/$FILE_NAME.xml")
            if (!legacyFile.exists()) return
            try {
                val legacy = app.getSharedPreferences(FILE_NAME, Context.MODE_PRIVATE)
                val values = legacy.all
                if (values.isEmpty()) return
                val editor = sp.edit()
                for ((key, value) in values) {
                    when (value) {
                        is Boolean -> editor.putBoolean(key, value)
                        is Long -> editor.putLong(key, value)
                        is Int -> editor.putInt(key, value)
                        is Float -> editor.putFloat(key, value)
                        is String -> editor.putString(key, value)
                    }
                }
                editor.putBoolean(KEY_MIGRATED, true)
                if (editor.commit()) {
                    try {
                        app.deleteSharedPreferences(FILE_NAME)
                    } catch (_: Exception) {
                    }
                }
            } catch (_: IllegalStateException) {
                // Credential storage is still locked; retry after the first unlock.
            } catch (_: Exception) {
            }
        }
    }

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

    /** True after the server rejected the device token (401/403) until re-pair, unpair or URL change. */
    var authRejected: Boolean
        get() = sp.getBoolean(KEY_AUTH_REJECTED, false)
        set(value) = sp.edit().putBoolean(KEY_AUTH_REJECTED, value).apply()

    /** Persists a 401/403 rejection together with disabling the worker. */
    fun markAuthRejected() {
        sp.edit()
            .putBoolean(KEY_AUTH_REJECTED, true)
            .putBoolean("worker_enabled", false)
            .commit()
    }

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
            .putBoolean(KEY_AUTH_REJECTED, false)
            .putBoolean(KEY_MIGRATED, true)
            .apply()
    }

    fun clearPairing() {
        sp.edit()
            .remove("ws_url")
            .remove("device_token")
            .remove("device_id")
            .remove("device_name")
            .putBoolean(KEY_AUTH_REJECTED, false)
            .apply()
    }

    private companion object {
        const val FILE_NAME = "opencuotp_worker"
        const val KEY_MIGRATED = "storage_migrated_v2"
        const val KEY_AUTH_REJECTED = "auth_rejected"
        val migrationLock = Any()
    }
}
