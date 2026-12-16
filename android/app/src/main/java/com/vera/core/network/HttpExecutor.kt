package com.vera.core.network

import com.google.gson.Gson
import com.google.gson.JsonSyntaxException
import com.vera.core.network.dto.ErrorEnvelopeDto
import java.io.IOException
import okhttp3.Request
import okhttp3.Response

/**
 * Runs a single JSON-over-HTTP request and classifies its outcome.
 *
 * It is the single place that maps a non-2xx status to a typed [ApiException] by
 * parsing the uniform JSON error envelope, so every feature — auth and cinema
 * rooms alike — fails identically instead of each re-implementing the mapping.
 * It closes the response it opens and never retries; it contains no
 * feature-specific knowledge beyond the shared error envelope.
 */
internal class HttpExecutor(
    private val http: HttpClient,
    private val gson: Gson,
) {

    /**
     * Runs [request] and returns the mapped value. Any non-2xx status or I/O
     * failure is translated into an [ApiException]; the response is always
     * closed here.
     */
    fun <T> execute(request: Request, mapSuccess: (String) -> T): T {
        // AUTH-TRACE: record execute start/finish, method, path, duration and outcome.
        // Duration is measured here (around the OkHttp execute + body read) so a
        // caller can see whether the call returned, timed out, or was interrupted.
        val startedAt = System.nanoTime()
        AuthTrace.log("httpds.executeStart", "method" to request.method, "path" to request.url.encodedPath)
        val response = try {
            http.execute(request)
        } catch (io: IOException) {
            // AUTH-TRACE: distinguish a socket read/connect timeout from other I/O
            // failures and from a thread interrupt (which is how an OkHttp call
            // surfaces cancellation while blocked in execute()).
            AuthTrace.log(
                "httpds.executeFailed",
                "method" to request.method,
                "path" to request.url.encodedPath,
                "durationMs" to ((System.nanoTime() - startedAt) / 1_000_000),
                "ex" to io.javaClass.simpleName,
                "interrupted" to Thread.currentThread().isInterrupted,
            )
            // Connection failures and timeouts.
            throw ApiException.Network(io.message ?: "network error", io)
        } catch (illegal: IllegalStateException) {
            AuthTrace.log(
                "httpds.executeFailed",
                "method" to request.method,
                "path" to request.url.encodedPath,
                "durationMs" to ((System.nanoTime() - startedAt) / 1_000_000),
                "ex" to illegal.javaClass.simpleName,
            )
            // OkHttp throws this for a request that was already executed or a
            // malformed request; surface it as a server-side failure.
            throw ApiException.Server(null, illegal.message ?: "request could not be executed")
        }
        return response.use {
            val text = it.bodyText()
            AuthTrace.log(
                "httpds.executeEnd",
                "method" to request.method,
                "path" to request.url.encodedPath,
                "durationMs" to ((System.nanoTime() - startedAt) / 1_000_000),
                "code" to it.code,
            )
            if (!it.isSuccessful) {
                throw it.toApiException(gson, text)
            }
            try {
                mapSuccess(text)
            } catch (_: JsonSyntaxException) {
                throw ApiException.Server(null, "malformed response")
            }
        }
    }
}

/**
 * Maps a non-successful [Response] to a typed [ApiException] using the uniform
 * error envelope (`{"error":{"code","message"}}`) shared across the API. A 401 is
 * an authentication rejection; every other 4xx is a validation-style rejection
 * carrying the backend's stable code; 5xx and anything else is a server fault.
 */
internal fun Response.toApiException(gson: Gson, body: String): ApiException {
    val envelope = try {
        gson.fromJson(body, ErrorEnvelopeDto::class.java)
    } catch (_: JsonSyntaxException) {
        null
    }
    val code = envelope?.error?.code
    val message = envelope?.error?.message ?: "request failed (HTTP $code)"
    return when {
        this.code == 401 -> ApiException.Unauthorized(code = code, message = message)
        this.code in 400..499 -> ApiException.Validation(code = code, message = message)
        else -> ApiException.Server(code = code, message = message)
    }
}
