package com.opencuotp.worker.net

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class QrPayloadTest {
    @Test
    fun parsesJsonPayload() {
        val parsed = QrPayload.parse("""{"url":"  HTTPS://otp.example.test/ ","code":"abcd-efgh"}""")
        assertEquals("https://otp.example.test", parsed?.url)
        assertEquals("ABCD-EFGH", parsed?.code)
    }

    @Test
    fun parsesUrlWithCodeQuery() {
        val parsed = QrPayload.parse("https://otp.example.test?code=abcd-efgh")
        assertEquals("https://otp.example.test", parsed?.url)
        assertEquals("ABCD-EFGH", parsed?.code)
    }

    @Test
    fun parsesUrlWithExtraQueryParameters() {
        val parsed = QrPayload.parse("https://otp.example.test/?foo=1&code=ABCD-EFGH&bar=2")
        assertEquals("https://otp.example.test", parsed?.url)
        assertEquals("ABCD-EFGH", parsed?.code)
    }

    @Test
    fun rejectsMalformedOrIncompletePayloads() {
        assertNull(QrPayload.parse(""))
        assertNull(QrPayload.parse("not a qr"))
        assertNull(QrPayload.parse("""{"url":"https://otp.example.test"}"""))
        assertNull(QrPayload.parse("""{"url":"https://otp.example.test","code":"1234"}"""))
        assertNull(QrPayload.parse("""{"url":"ftp://otp.example.test","code":"ABCD-EFGH"}"""))
        assertNull(QrPayload.parse("https://otp.example.test"))
        assertNull(QrPayload.parse("https://otp.example.test?code=1234"))
        assertNull(QrPayload.parse("""{"bad json"""))
    }

    @Test
    fun formatsManualCodeInput() {
        assertEquals("ABCD-EFGH", QrPayload.formatCode("abcd efgh"))
        assertEquals("ABCD", QrPayload.formatCode("abcd"))
        assertEquals("", QrPayload.formatCode(""))
    }
}
