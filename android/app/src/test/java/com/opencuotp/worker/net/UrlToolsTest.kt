package com.opencuotp.worker.net

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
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

    @Test
    fun acceptsMatchingPairingWsUrl() {
        assertTrue(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test/ws/worker"))
        assertTrue(UrlTools.isValidPairingWsUrl("https://otp.example.test/", "wss://otp.example.test:443/ws/worker"))
        assertTrue(UrlTools.isValidPairingWsUrl("http://10.0.2.2:8080", "ws://10.0.2.2:8080/ws/worker"))
        assertTrue(UrlTools.isValidPairingWsUrl("http://localhost", "ws://localhost:80/ws/worker"))
    }

    @Test
    fun rejectsCrossHostPairingWsUrl() {
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://evil.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test.evil.test/ws/worker"))
    }

    @Test
    fun rejectsWrongSchemeOrDowngrade() {
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "ws://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "https://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("http://10.0.2.2:8080", "wss://10.0.2.2:8080/ws/worker"))
    }

    @Test
    fun rejectsWrongPort() {
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test:444/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test:8443", "wss://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("http://10.0.2.2:8080", "ws://10.0.2.2:8081/ws/worker"))
    }

    @Test
    fun rejectsQueryFragmentCredentialsAndWrongPath() {
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test/ws/worker?x=1"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test/ws/worker#frag"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://user:pass@otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test/ws/worker/"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test/other"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://otp.example.test"))
    }

    @Test
    fun comparesHostsCaseInsensitively() {
        assertTrue(UrlTools.isValidPairingWsUrl("https://OTP.Example.TEST", "wss://otp.example.test/ws/worker"))
        assertTrue(UrlTools.isValidPairingWsUrl("https://otp.example.test", "wss://OTP.EXAMPLE.TEST/ws/worker"))
        assertTrue(UrlTools.sameOrigin("https://OTP.Example.TEST", "wss://otp.example.test/ws/worker"))
    }

    @Test
    fun rejectsBaseWithPathQueryFragmentOrCredentials() {
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test/sub", "wss://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test?x=1", "wss://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://otp.example.test#frag", "wss://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidPairingWsUrl("https://user:pass@otp.example.test", "wss://otp.example.test/ws/worker"))
        assertFalse(UrlTools.isValidBaseUrl("https://otp.example.test/sub"))
        assertTrue(UrlTools.isValidBaseUrl("https://otp.example.test/"))
        assertTrue(UrlTools.isValidBaseUrl("http://10.0.2.2:8080"))
    }

    @Test
    fun computesCanonicalOriginAndSameOrigin() {
        assertEquals("https://otp.example.test", UrlTools.origin("https://otp.example.test/any/path"))
        assertEquals("https://otp.example.test", UrlTools.origin("wss://OTP.Example.test:443/ws/worker"))
        assertEquals("http://10.0.2.2:8080", UrlTools.origin("ws://10.0.2.2:8080/ws/worker"))
        assertEquals("", UrlTools.origin("https://otp.example.test/?x=1"))
        assertTrue(UrlTools.sameOrigin("https://otp.example.test", "https://otp.example.test:443"))
        assertTrue(UrlTools.sameOrigin("https://otp.example.test", "wss://otp.example.test/ws/worker"))
        assertFalse(UrlTools.sameOrigin("https://otp.example.test", "http://otp.example.test"))
        assertFalse(UrlTools.sameOrigin("https://otp.example.test", "https://otp.example.test:8443"))
        assertFalse(UrlTools.sameOrigin("https://otp.example.test", "https://evil.example.test"))
    }
}
