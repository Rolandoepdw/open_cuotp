package com.opencuotp.worker.net

import org.junit.Assert.assertEquals
import org.junit.Test

class UrlToolsTest {
    @Test
    fun normalizesWhitespaceCaseAndTrailingSlash() {
        assertEquals("https://otp.example.test", UrlTools.normalizeBaseUrl("  HTTPS://otp.example.test/  "))
        assertEquals("http://10.0.2.2:8080", UrlTools.normalizeBaseUrl("http://10.0.2.2:8080///"))
    }

    @Test
    fun convertsWebSocketSchemesToHttpBase() {
        assertEquals("https://otp.example.test", UrlTools.normalizeBaseUrl("wss://otp.example.test"))
        assertEquals("http://10.0.2.2:8080", UrlTools.normalizeBaseUrl("ws://10.0.2.2:8080/"))
    }

    @Test
    fun defaultsToHttpsWhenSchemeIsOmitted() {
        assertEquals("https://otp.example.test", UrlTools.normalizeBaseUrl("otp.example.test"))
    }

    @Test
    fun rejectsEmptyAndMalformedValues() {
        assertEquals("", UrlTools.normalizeBaseUrl(""))
        assertEquals("", UrlTools.normalizeBaseUrl("   "))
        assertEquals("", UrlTools.normalizeBaseUrl("ftp://otp.example.test"))
        assertEquals("", UrlTools.normalizeBaseUrl("https://"))
        assertEquals("", UrlTools.normalizeBaseUrl("https://host with spaces"))
    }

    @Test
    fun buildsPairAndWebSocketEndpoints() {
        assertEquals("https://otp.example.test/api/worker/pair", UrlTools.pairEndpoint("https://otp.example.test/"))
        assertEquals("wss://otp.example.test/ws/worker", UrlTools.wsUrlFromBase("https://otp.example.test/"))
        assertEquals("ws://10.0.2.2:8080/ws/worker", UrlTools.wsUrlFromBase("http://10.0.2.2:8080"))
        assertEquals("", UrlTools.wsUrlFromBase(""))
    }
}
