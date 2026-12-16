package com.vera.feature.auth.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.User
import com.vera.feature.auth.domain.UserRole
import com.vera.feature.auth.presentation.FakeTokenStorage

/** A scripted, in-memory [AuthRemoteDataSource] for repository tests. */
class FakeAuthRemoteDataSource : AuthRemoteDataSource {

    var registerResult: Pair<User, String> = SAMPLE_USER to "new-token"
    var loginResult: Pair<User, String> = SAMPLE_USER to "login-token"
    var meResult: User = SAMPLE_USER
    var registerError: Throwable? = null
    var loginError: Throwable? = null
    var meError: Throwable? = null
    var logoutError: Throwable? = null

    var logoutCalls = 0
        private set

    override fun register(email: String, password: String): Pair<User, String> {
        registerError?.let { throw it }
        return registerResult
    }

    override fun login(email: String, password: String): Pair<User, String> {
        loginError?.let { throw it }
        return loginResult
    }

    override fun me(token: String): User {
        meError?.let { throw it }
        return meResult
    }

    override fun logout(token: String) {
        logoutCalls++
        logoutError?.let { throw it }
    }

    companion object {
        val SAMPLE_USER = User(
            id = "11111111-1111-1111-1111-111111111111",
            email = "user@example.com",
            role = UserRole.User,
            createdAt = "2026-01-01T00:00:00Z",
            updatedAt = "2026-01-01T00:00:00Z",
        )
    }
}
