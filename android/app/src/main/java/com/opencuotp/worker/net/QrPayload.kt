package com.opencuotp.worker.net

import org.json.JSONObject

/** Parses the QR payload shown by the OpenCuOTP panel (JSON {url, code} or URL?code=). */
object QrPayload {
    data class Parsed(val url: String, val code: String)

    fun parse(raw: String): Parsed? {
        val text = raw.trim()
        if (text.isEmpty()) return null
        return if (text.startsWith("{")) parseJson(text) else parseUrlWithCode(text)
    }

    /** Formats user input as XXXX-XXXX, truncating extra characters (manual entry helper). */
    fun formatCode(raw: String): String {
        val clean = cleanCode(raw)
        return if (clean.length > 4) {
            clean.substring(0, 4) + "-" + clean.substring(4, minOf(clean.length, 8))
        } else {
            clean
        }
    }

    private fun parseJson(text: String): Parsed? {
        return try {
            val obj = JSONObject(text)
            val url = UrlTools.normalizeBaseUrl(obj.optString("url"))
            val code = strictCode(obj.optString("code"))
            if (url.isEmpty() || code == null) null else Parsed(url, code)
        } catch (_: Exception) {
            null
        }
    }

    private fun parseUrlWithCode(text: String): Parsed? {
        val queryStart = text.indexOf('?')
        if (queryStart <= 0) return null
        val basePart = text.substring(0, queryStart)
        if (basePart.contains('#')) return null
        val query = text.substring(queryStart + 1).substringBefore('#')
        var rawCode: String? = null
        for (part in query.split('&')) {
            val eq = part.indexOf('=')
            if (eq <= 0) continue
            if (part.substring(0, eq) == "code") {
                rawCode = part.substring(eq + 1)
                break
            }
        }
        val code = strictCode(rawCode ?: return null) ?: return null
        val url = UrlTools.normalizeBaseUrl(basePart)
        if (url.isEmpty()) return null
        return Parsed(url, code)
    }

    private fun strictCode(raw: String): String? {
        val clean = cleanCode(raw)
        if (clean.length != 8) return null
        return clean.substring(0, 4) + "-" + clean.substring(4)
    }

    private fun cleanCode(raw: String): String = raw.uppercase().filter { it.isLetterOrDigit() }
}
