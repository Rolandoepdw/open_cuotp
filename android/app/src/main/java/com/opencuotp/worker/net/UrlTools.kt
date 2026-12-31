package com.opencuotp.worker.net

import java.net.URI

/** Helpers for the server base URL / websocket URL pair. */
object UrlTools {
    /** Normalizes user input to an http(s) base URL. Accepts ws/wss by converting them. */
    fun normalizeBaseUrl(raw: String): String {
        var value = raw.trim()
        if (value.isEmpty()) return ""
        if (value.startsWith("wss://", ignoreCase = true)) {
            value = "https://" + value.substring(6)
        } else if (value.startsWith("ws://", ignoreCase = true)) {
            value = "http://" + value.substring(5)
        } else if (!value.startsWith("http://", ignoreCase = true) && !value.startsWith("https://", ignoreCase = true)) {
            value = "https://$value"
        }
        value = value.trimEnd('/')
        return try {
            val uri = URI(value)
            if (uri.scheme != "http" && uri.scheme != "https") return ""
            if (uri.host.isNullOrBlank()) return ""
            value
        } catch (_: Exception) {
            ""
        }
    }

    fun pairEndpoint(baseUrl: String): String = baseUrl.trimEnd('/') + "/api/worker/pair"

    fun wsUrlFromBase(baseUrl: String): String {
        val base = normalizeBaseUrl(baseUrl)
        return when {
            base.startsWith("https://") -> "wss://" + base.removePrefix("https://") + "/ws/worker"
            base.startsWith("http://") -> "ws://" + base.removePrefix("http://") + "/ws/worker"
            else -> ""
        }
    }
}
