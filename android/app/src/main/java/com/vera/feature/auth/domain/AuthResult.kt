package com.vera.feature.auth.domain

/** Outcome of an authentication operation. */
sealed interface AuthResult {

    /** The operation succeeded and [user] is the authenticated account. */
    data class Success(val user: User) : AuthResult

    /** The operation failed; [error] describes why. */
    data class Failure(val error: AuthError) : AuthResult
}
