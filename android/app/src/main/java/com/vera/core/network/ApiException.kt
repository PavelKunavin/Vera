package com.vera.core.network

/**
 * Typed failures raised by the HTTP transport layer.
 *
 * The repository maps these into [com.vera.feature.auth.domain.AuthError] so the
 * rest of the app never depends on HTTP details. Keeping the categories explicit
 * lets the UI distinguish a temporary network problem (retry, keep the session)
 * from an authentication rejection (clear the session) and from server faults.
 */
sealed class ApiException(message: String, cause: Throwable? = null) : Exception(message, cause) {

    /** The request never reached a valid HTTP response (offline, DNS, timeout). */
    class Network(message: String, cause: Throwable? = null) : ApiException(message, cause)

    /** HTTP 401: the credentials or the bearer token were rejected. */
    class Unauthorized(val code: String?, message: String) : ApiException(message)

    /**
     * HTTP 400/409/413: the request was understood but rejected because of its
     * content (invalid email/password, email already taken, oversized body).
     */
    class Validation(val code: String?, message: String) : ApiException(message)

    /** HTTP 5xx or an unexpected status/response the client cannot interpret. */
    class Server(val code: String?, message: String) : ApiException(message)
}
