package com.vera.feature.cinemaroom.domain

/**
 * Domain-level cinema room failures. Like [com.vera.feature.auth.domain.AuthError]
 * it is independent of HTTP and Android so it can be unit-tested on the JVM.
 */
sealed interface CinemaRoomError {

    /** No session token is stored locally, so nothing can be requested. */
    data object NoSession : CinemaRoomError

    /** The backend rejected the bearer token (HTTP 401). */
    data object Unauthorized : CinemaRoomError

    /**
     * The room does not exist or the caller is not a member (HTTP 404). The
     * backend deliberately makes these indistinguishable, so the client must not
     * tell the user which one it was.
     */
    data object NotFound : CinemaRoomError

    /** The caller is a member but lacks the required role (HTTP 403). */
    data object Forbidden : CinemaRoomError

    /**
     * The request was rejected because of its content (HTTP 400/409/413).
     * [code] is the stable backend error code (for example `invalid_name`).
     */
    data class Validation(val code: String?, val message: String?) : CinemaRoomError

    /** A temporary failure: the request did not reach the backend. */
    data object Network : CinemaRoomError

    /** The backend failed or returned something the client cannot interpret. */
    data object Server : CinemaRoomError
}
