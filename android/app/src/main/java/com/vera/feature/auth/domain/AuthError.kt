package com.vera.feature.auth.domain

/**
 * Domain-level authentication failures. This type is intentionally independent
 * of HTTP and of Android so it can be unit-tested on the JVM.
 */
sealed interface AuthError {

    /** No session token is stored, so there is nothing to restore. */
    data object NoSession : AuthError

    /** The backend rejected the credentials or the stored token (HTTP 401). */
    data object Unauthorized : AuthError

    /**
     * A temporary failure: the request did not reach the backend.
     *
     * The original transport [cause] (usually an [java.io.IOException]) is kept
     * so the precise failure is never lost, and [diagnostic] is a safe,
     * non-sensitive classification of it that may be logged in debug builds.
     * Neither field is ever shown in the user-facing UI.
     */
    data class Network(
        val diagnostic: NetworkDiagnostic,
        val cause: Throwable? = null,
    ) : AuthError

    /**
     * The request was rejected because of its content. [code] is the stable
     * backend error code (for example `email_taken`), [message] is its message.
     */
    data class Validation(val code: String?, val message: String?) : AuthError

    /** The backend failed or returned something the client cannot interpret. */
    data object Server : AuthError
}
