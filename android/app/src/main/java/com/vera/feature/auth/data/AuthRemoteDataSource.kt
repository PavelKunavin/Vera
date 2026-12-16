package com.vera.feature.auth.data

import com.vera.feature.auth.domain.User

/**
 * The remote identity operations the repository needs.
 *
 * It is an interface so the repository's token and error-handling logic can be
 * unit-tested on the JVM with a fake, without HTTP. The concrete implementation
 * lives in [HttpAuthRemoteDataSource].
 */
interface AuthRemoteDataSource {
    /** POST /auth/register; returns the created user and the session token. */
    fun register(email: String, password: String): Pair<User, String>

    /** POST /auth/login; returns the user and the session token. */
    fun login(email: String, password: String): Pair<User, String>

    /** GET /me with the given bearer token. */
    fun me(token: String): User

    /** POST /auth/logout with the given bearer token. */
    fun logout(token: String)
}
