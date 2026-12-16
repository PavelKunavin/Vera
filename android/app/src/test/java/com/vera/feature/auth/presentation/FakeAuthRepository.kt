package com.vera.feature.auth.presentation

import com.vera.feature.auth.domain.AuthRepository
import com.vera.feature.auth.domain.AuthResult
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.auth.domain.User
import com.vera.feature.auth.domain.UserRole

/** A scripted, in-memory [AuthRepository] for ViewModel tests. */
class FakeAuthRepository(
    var registerResult: AuthResult = AuthResult.Success(SAMPLE_USER),
    var loginResult: AuthResult = AuthResult.Success(SAMPLE_USER),
    var restoreResult: AuthResult = AuthResult.Failure(com.vera.feature.auth.domain.AuthError.NoSession),
    var registerThrows: Throwable? = null,
    var loginThrows: Throwable? = null,
    var restoreThrows: Throwable? = null,
    var logoutThrows: Throwable? = null,
) : AuthRepository {

    var logoutCalls = 0
        private set
    var lastLoginEmail: String? = null
        private set
    var lastRegisterEmail: String? = null
        private set

    override suspend fun register(email: String, password: String): AuthResult {
        lastRegisterEmail = email
        registerThrows?.let { throw it }
        return registerResult
    }

    override suspend fun login(email: String, password: String): AuthResult {
        lastLoginEmail = email
        loginThrows?.let { throw it }
        return loginResult
    }

    override suspend fun restoreSession(): AuthResult {
        restoreThrows?.let { throw it }
        return restoreResult
    }

    override suspend fun logout() {
        logoutCalls++
        logoutThrows?.let { throw it }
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

/** Records token writes so tests can assert the token lifecycle. */
class FakeTokenStorage(initialToken: String? = null) : AuthTokenStorage {
    private var token: String? = initialToken
    override fun load(): String? = token
    override fun save(token: String) {
        this.token = token
    }
    override fun clear() {
        token = null
    }
    fun current(): String? = token
}
