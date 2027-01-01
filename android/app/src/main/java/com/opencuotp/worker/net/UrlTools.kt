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

    /**
     * A base URL is a plain http(s) origin: no credentials, path, query or
     * fragment. Production deployments live at the root of their host.
     */
    fun isValidBaseUrl(raw: String): Boolean {
        val base = normalizeBaseUrl(raw)
        if (base.isEmpty()) return false
        val uri = parseUri(base) ?: return false
        val scheme = uri.scheme?.lowercase()
        if (scheme != "http" && scheme != "https") return false
        if (uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null) return false
        val path = uri.rawPath.orEmpty()
        if (path.isNotEmpty() && path != "/") return false
        return !uri.host.isNullOrBlank()
    }

    /**
     * Canonical origin (`http(s)://host[:port]`, default ports omitted) for an
     * http(s)/ws(s) URL. Returns "" when invalid or when it carries credentials,
     * query or fragment. ws/wss are mapped to http/https.
     */
    fun origin(raw: String): String {
        val uri = parseUri(raw) ?: return ""
        if (uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null) return ""
        val httpScheme = httpSchemeOf(uri) ?: return ""
        val host = uri.host?.lowercase()?.takeIf { it.isNotBlank() } ?: return ""
        val port = effectivePort(httpScheme, uri.port)
        val defaultPort = defaultPort(httpScheme)
        return if (port == defaultPort) "$httpScheme://$host" else "$httpScheme://$host:$port"
    }

    /** True when both URLs are valid and share scheme, host (case-insensitive) and effective port. */
    fun sameOrigin(a: String, b: String): Boolean {
        val originA = origin(a)
        return originA.isNotEmpty() && originA == origin(b)
    }

    /**
     * Validates the pairing response `ws_url` against the normalized base URL:
     * - base must be a plain http(s) origin with no credentials/query/fragment
     * - https requires wss (and http requires ws)
     * - host (case-insensitive) and effective port must match
     * - path must be exactly `/ws/worker`, without credentials, query or fragment
     */
    fun isValidPairingWsUrl(baseUrlRaw: String, wsUrlRaw: String): Boolean {
        if (!isValidBaseUrl(baseUrlRaw)) return false
        val base = normalizeBaseUrl(baseUrlRaw)
        val baseUri = parseUri(base) ?: return false
        val baseScheme = baseUri.scheme?.lowercase() ?: return false
        val baseHost = baseUri.host?.lowercase()?.takeIf { it.isNotBlank() } ?: return false

        val wsUri = parseUri(wsUrlRaw) ?: return false
        val wsScheme = wsUri.scheme?.lowercase() ?: return false
        val expectedWsScheme = if (baseScheme == "https") "wss" else "ws"
        if (wsScheme != expectedWsScheme) return false
        if (wsUri.rawUserInfo != null || wsUri.rawQuery != null || wsUri.rawFragment != null) return false
        val wsHost = wsUri.host?.lowercase()?.takeIf { it.isNotBlank() } ?: return false
        if (wsHost != baseHost) return false
        if (effectivePort(baseScheme, baseUri.port) != effectivePort(wsScheme, wsUri.port)) return false
        return wsUri.rawPath == "/ws/worker"
    }

    private fun parseUri(raw: String): URI? {
        if (raw.isBlank()) return null
        return try {
            URI(raw)
        } catch (_: Exception) {
            null
        }
    }

    private fun httpSchemeOf(uri: URI): String? = when (uri.scheme?.lowercase()) {
        "http", "ws" -> "http"
        "https", "wss" -> "https"
        else -> null
    }

    private fun defaultPort(httpScheme: String): Int = if (httpScheme == "https") 443 else 80

    private fun effectivePort(scheme: String, port: Int): Int {
        if (port != -1) return port
        return when (scheme) {
            "https", "wss" -> 443
            "http", "ws" -> 80
            else -> -1
        }
    }
}
