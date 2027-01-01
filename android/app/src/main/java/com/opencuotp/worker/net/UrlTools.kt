package com.opencuotp.worker.net

import java.net.URI

/** Helpers for the server base URL / websocket URL pair. */
object UrlTools {
    /** Normalizes user input to an http(s) base URL. Accepts ws/wss by converting them. */
    fun normalizeBaseUrl(raw: String): String {
        var value = raw.trim()
        if (value.isEmpty()) return ""
        // Lowercase the scheme explicitly: URI preserves case and "HTTPS://host"
        // would otherwise fail the scheme check below. Reject unknown schemes
        // instead of silently prepending https:// to them.
        val sep = value.indexOf("://")
        if (sep > 0) {
            val scheme = value.substring(0, sep).lowercase()
            if (scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss") return ""
            value = scheme + value.substring(sep)
        }
        value = when {
            value.startsWith("wss://") -> "https://" + value.substring(6)
            value.startsWith("ws://") -> "http://" + value.substring(5)
            value.startsWith("http://") || value.startsWith("https://") -> value
            else -> "https://$value"
        }
        value = value.trimEnd('/')
        return try {
            val uri = URI(value)
            val scheme = uri.scheme?.lowercase()
            if (scheme != "http" && scheme != "https") return ""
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
