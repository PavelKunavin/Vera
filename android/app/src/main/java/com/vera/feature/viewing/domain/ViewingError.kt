package com.vera.feature.viewing.domain

/**
 * Domain-level failures for the viewing + billing flow. Like the other features'
 * errors it is independent of HTTP and Android so it can be unit-tested on the
 * JVM.
 */
sealed interface ViewingError {

    /** No session token is stored locally. */
    data object NoSession : ViewingError

    /** The backend rejected the bearer token (HTTP 401). */
    data object Unauthorized : ViewingError

    /** The session, room or payment does not exist (HTTP 404). */
    data object NotFound : ViewingError

    /** The caller is not allowed to perform the operation (HTTP 403). */
    data object Forbidden : ViewingError

    /** A state conflict: the session cannot move to that state right now. */
    data class Conflict(val code: String?, val message: String?) : ViewingError

    /** The request was rejected because of its content (HTTP 400/422). */
    data class Validation(val code: String?, val message: String?) : ViewingError

    /** A temporary failure: the request did not reach the backend. */
    data object Network : ViewingError

    /** The backend failed or returned something the client cannot interpret. */
    data object Server : ViewingError
}
