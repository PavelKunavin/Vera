package com.vera.core.network

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test

/**
 * Tests for [HttpClient.newRequest]'s body handling.
 *
 * This reproduces the publish bug: a bodyless POST (publish/unpublish, logout,
 * join, the playback commands) previously built the request with a null body,
 * which OkHttp rejects with `IllegalArgumentException("method POST must have a
 * request body.")` before the call ever leaves the device. Such endpoints must
 * instead carry an empty body; GET/HEAD must still carry none.
 */
class HttpClientRequestTest {

    private val http = HttpClient(baseUrl = "http://127.0.0.1:8081")

    @Test
    fun `a bodyless POST builds an empty body instead of throwing`() {
        val request = http.newRequest(path = "/admin/catalog/films/x/publish", method = "POST")

        assertEquals("POST", request.method)
        // The bug was a thrown IllegalArgumentException here; an empty body is
        // what lets the request reach the backend.
        assertNotNull("a POST must carry a body", request.body)
        assertEquals(0L, request.body!!.contentLength())
    }

    @Test
    fun `a bodyless PUT builds an empty body`() {
        val request = http.newRequest(path = "/x", method = "PUT")

        assertNotNull(request.body)
        assertEquals(0L, request.body!!.contentLength())
    }

    @Test
    fun `a bodyless DELETE builds an empty body`() {
        // A DELETE may carry a body; giving it an empty one is harmless and
        // keeps every non-GET/HEAD method on the same path.
        val request = http.newRequest(path = "/viewing-sessions/x/participants/me", method = "DELETE")

        assertNotNull(request.body)
    }

    @Test
    fun `GET has no body`() {
        val request = http.newRequest(path = "/catalog", method = "GET")

        assertNull("a GET must not carry a body", request.body)
    }

    @Test
    fun `HEAD has no body`() {
        val request = http.newRequest(path = "/catalog", method = "HEAD")

        assertNull(request.body)
    }

    @Test
    fun `a JSON body is sent verbatim with a JSON content type`() {
        val json = """{"title":"A Film"}"""
        val request = http.newRequest(
            path = "/admin/catalog/films",
            method = "POST",
            jsonBody = json,
        )

        val body = request.body
        assertNotNull(body)
        assertEquals("application/json; charset=utf-8", body!!.contentType().toString())
        assertEquals(json.toByteArray(Charsets.UTF_8).size.toLong(), body.contentLength())
    }

    @Test
    fun `the bearer token and explicit headers are attached`() {
        val request = http.newRequest(
            path = "/admin/catalog/films",
            method = "GET",
            bearerToken = "secret-token",
            headers = mapOf("X-Vera-Extra" to "1"),
        )

        assertEquals("Bearer secret-token", request.header("Authorization"))
        assertEquals("1", request.header("X-Vera-Extra"))
    }

    @Test
    fun `the request is built against the configured base URL`() {
        val request = http.newRequest(path = "/admin/catalog/films", method = "GET")

        assertEquals("http://127.0.0.1:8081/admin/catalog/films", request.url.toString())
    }
}
