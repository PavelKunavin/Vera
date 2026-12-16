package com.vera.feature.auth.domain

/**
 * The authentication contract used by the presentation layer. Implementations
 * live in the data layer and own token persistence and HTTP.
 *
 * All functions are suspend so callers can cancel them with their coroutine
 * scope; none of them block the main thread.
 */
interface AuthRepository {

    /** Registers a new account; on success the session token is stored. */
    suspend fun register(email: String, password: String): AuthResult

    /** Signs in an existing account; on success the session token is stored. */
    suspend fun login(email: String, password: String): AuthResult

    /**
     * Restores the session from the stored token by calling `GET /me`.
     *
     * Returns [AuthError.NoSession] when no token is stored, [AuthError.Unauthorized]
     * (after clearing the token) when the backend rejects it, and a non-mutating
     * error such as [AuthError.Network] when the check could not be completed —
     * in that case the stored token is kept so the user can retry.
     */
    suspend fun restoreSession(): AuthResult

    /**
     * Revokes the session on the backend and always clears the local token,
     * even when the network call fails, so the user is never stuck signed in.
     */
    suspend fun logout()
}
