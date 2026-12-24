package com.vera.core.network

import java.io.IOException
import java.util.concurrent.TimeUnit
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response

/**
 * A minimal JSON-over-HTTP client built on OkHttp.
 *
 * It performs a single request per call, applies connection/read timeouts, and
 * never retries automatically: callers decide whether a retry is appropriate.
 * It returns the raw [Response] so the caller can map status codes into domain
 * errors; it does not know about any specific endpoint.
 *
 * Cancellation: OkHttp calls run on the calling thread. Because every call is
 * made from a coroutine, cancellation propagates as an interrupt; the client is
 * closed by its owner (the composition root) when the process ends.
 */
class HttpClient(baseUrl: String, client: OkHttpClient = defaultClient()) {

    private val baseUrl: String = baseUrl.trimEnd('/')
    private val client: OkHttpClient = client

    /**
     * The absolute URL for [path], built against the configured base. It lets a
     * caller that is not OkHttp (a media player, for example) address the same
     * backend without duplicating the base-URL handling.
     */
    fun absoluteUrl(path: String): String = baseUrl + path

    /** Executes [request] and returns the response. The caller must close it. */
    fun execute(request: Request): Response = client.newCall(request).execute()

    /**
     * Builds a request against the configured [baseUrl] for [path].
     *
     * A null [jsonBody] does not mean "no body is allowed". OkHttp refuses to
     * build a POST/PUT/PATCH without one, throwing
     * `IllegalArgumentException("method POST must have a request body.")`, and
     * several endpoints are bodyless: publish/unpublish, logout, joining a
     * session and the playback commands carry their input in the path or a
     * header. So when no JSON body is supplied the request is given an empty
     * body. GET and HEAD must not carry a body, so they keep null.
     */
    fun newRequest(
        path: String,
        method: String,
        bearerToken: String? = null,
        jsonBody: String? = null,
        headers: Map<String, String> = emptyMap(),
    ): Request {
        val body = jsonBody?.toBody()
            ?: if (permitsRequestBody(method)) ByteArray(0).toRequestBody(null) else null
        val builder = Request.Builder().url(baseUrl + path).method(method, body)
        if (bearerToken != null) {
            builder.header("Authorization", "Bearer $bearerToken")
        }
        for ((name, value) in headers) {
            builder.header(name, value)
        }
        return builder.build()
    }

    /**
     * Builds a request whose body is the given [body]. It is used for a binary
     * upload (a media file), where the body must not be JSON: the caller
     * supplies a streaming [RequestBody] so a large file is never materialised
     * in memory. The [contentType] becomes the request's `Content-Type`, which
     * the backend treats as the asset's declared media type.
     */
    fun newBodyRequest(
        path: String,
        method: String,
        contentType: String,
        body: RequestBody,
        bearerToken: String? = null,
        headers: Map<String, String> = emptyMap(),
    ): Request {
        val builder = Request.Builder()
            .url(baseUrl + path)
            .method(method, body)
            .header("Content-Type", contentType)
        if (bearerToken != null) {
            builder.header("Authorization", "Bearer $bearerToken")
        }
        for ((name, value) in headers) {
            builder.header(name, value)
        }
        return builder.build()
    }

    /**
     * Opens a WebSocket for [request] (the URL and the Authorization header are
     * built by [newRequest], exactly like REST calls) and reports its lifecycle
     * through [listener]. The underlying OkHttp dispatcher is non-blocking, so
     * this returns immediately; the caller closes the socket when done.
     */
    fun openWebSocket(request: Request, listener: okhttp3.WebSocketListener): okhttp3.WebSocket =
        client.newWebSocket(request, listener)

    private fun String.toBody(): RequestBody =
        toRequestBody(JSON_MEDIA_TYPE)

    /**
     * Whether [method] may carry a request body. It mirrors OkHttp's own rule:
     * GET and HEAD must not; every other method may, and for POST/PUT/PATCH
     * OkHttp requires one. It decides whether a bodyless request must be given an
     * empty body rather than null.
     */
    private fun permitsRequestBody(method: String): Boolean = method != "GET" && method != "HEAD"

    companion object {
        private val JSON_MEDIA_TYPE = "application/json; charset=utf-8".toMediaType()

        /**
         * Timeouts keep a flaky connection from hanging the UI forever. They were
         * temporarily disabled for a network investigation and are restored here;
         * the values are generous enough for a slow device/loopback backend while
         * still bounding an unresponsive call. Error handling, coroutine
         * cancellation/resource release and the no-retry policy are unchanged.
         */
        fun defaultClient(): OkHttpClient = OkHttpClient.Builder()
            .connectTimeout(30, TimeUnit.SECONDS)
            .readTimeout(30, TimeUnit.SECONDS)
            .writeTimeout(30, TimeUnit.SECONDS)
            .callTimeout(60, TimeUnit.SECONDS)
            .retryOnConnectionFailure(false)
            .build()
    }
}

/** Reads the whole body as text, translating I/O failures into [ApiException.Network]. */
internal fun Response.bodyText(): String =
    try {
        body?.string().orEmpty()
    } catch (io: IOException) {
        throw ApiException.Network("failed to read response body", io)
    }
