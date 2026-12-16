package com.vera.feature.auth.domain

import java.io.IOException
import java.net.ConnectException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.net.UnknownServiceException
import org.junit.Assert.assertEquals
import org.junit.Test

/**
 * JVM unit tests for [NetworkDiagnostic], the safe classification that lets a
 * debug build distinguish a cleartext rejection from a refused connection, a
 * timeout or a DNS failure.
 */
class NetworkDiagnosticTest {

    @Test
    fun `cleartext rejection is classified as CleartextBlocked`() {
        val cause = UnknownServiceException(
            "CLEARTEXT communication to 127.0.0.1 not permitted by network security policy",
        )

        val diagnostic = NetworkDiagnostic.from(cause)

        assertEquals(NetworkFailureKind.CleartextBlocked, diagnostic.kind)
        assertEquals("UnknownServiceException", diagnostic.exceptionType)
    }

    @Test
    fun `other UnknownServiceException is not reported as cleartext`() {
        val diagnostic = NetworkDiagnostic.from(UnknownServiceException("unsupported service"))

        assertEquals(NetworkFailureKind.Unknown, diagnostic.kind)
    }

    @Test
    fun `connection refused is classified as ConnectionRefused`() {
        val diagnostic = NetworkDiagnostic.from(ConnectException("Connection refused"))

        assertEquals(NetworkFailureKind.ConnectionRefused, diagnostic.kind)
        assertEquals("ConnectException", diagnostic.exceptionType)
    }

    @Test
    fun `socket timeout is classified as Timeout`() {
        val diagnostic = NetworkDiagnostic.from(SocketTimeoutException("connect timed out"))

        assertEquals(NetworkFailureKind.Timeout, diagnostic.kind)
        assertEquals("SocketTimeoutException", diagnostic.exceptionType)
    }

    @Test
    fun `unknown host is classified as DnsFailure`() {
        val diagnostic = NetworkDiagnostic.from(UnknownHostException("api.example"))

        assertEquals(NetworkFailureKind.DnsFailure, diagnostic.kind)
        assertEquals("UnknownHostException", diagnostic.exceptionType)
    }

    @Test
    fun `generic IOException falls back to Unknown`() {
        val diagnostic = NetworkDiagnostic.from(IOException("boom"))

        assertEquals(NetworkFailureKind.Unknown, diagnostic.kind)
        assertEquals("IOException", diagnostic.exceptionType)
    }

    @Test
    fun `null cause is classified as Unknown with no type`() {
        val diagnostic = NetworkDiagnostic.from(null)

        assertEquals(NetworkFailureKind.Unknown, diagnostic.kind)
        assertEquals("none", diagnostic.exceptionType)
    }

    @Test
    fun `diagnostic never contains the raw exception message`() {
        // A defensive check that secrets placed in an exception message do not
        // leak into the safe diagnostic that is shown/logged.
        val secret = "password=hunter2 token=abc123"
        val diagnostic = NetworkDiagnostic.from(IOException(secret))

        val text = "${diagnostic.kind} ${diagnostic.exceptionType} ${diagnostic.detail}"
        assert(!text.contains("hunter2")) { "diagnostic leaked a password: $text" }
        assert(!text.contains("abc123")) { "diagnostic leaked a token: $text" }
    }
}
