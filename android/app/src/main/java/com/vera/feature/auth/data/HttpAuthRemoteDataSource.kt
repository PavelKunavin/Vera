package com.vera.feature.auth.data

import com.google.gson.Gson
import com.vera.core.network.ApiException
import com.vera.core.network.HttpClient
import com.vera.core.network.HttpExecutor
import com.vera.core.network.dto.AccountDto
import com.vera.core.network.dto.AuthSessionDto
import com.vera.core.network.dto.CredentialsDto
import com.vera.feature.auth.domain.User
import com.vera.feature.auth.domain.UserRole
import okhttp3.Request

/**
 * The HTTP implementation of [AuthRemoteDataSource]. It maps transport results
 * into domain models or typed [ApiException]s and holds no token state; the
 * repository decides when to read or write the token.
 *
 * Error classification (status -> [ApiException], response closing, no-retry) is
 * shared with the other feature remote data sources through [HttpExecutor], so
 * every feature fails identically instead of re-implementing the mapping.
 */
class HttpAuthRemoteDataSource(
    http: HttpClient,
    private val gson: Gson,
) : AuthRemoteDataSource {

    private val http = http
    private val executor = HttpExecutor(http, gson)

    override fun register(email: String, password: String): Pair<User, String> {
        val body = gson.toJson(CredentialsDto(email = email, password = password))
        val request = http.newRequest(path = "/auth/register", method = "POST", jsonBody = body)
        return executeSession(request)
    }

    override fun login(email: String, password: String): Pair<User, String> {
        val body = gson.toJson(CredentialsDto(email = email, password = password))
        val request = http.newRequest(path = "/auth/login", method = "POST", jsonBody = body)
        return executeSession(request)
    }

    override fun me(token: String): User {
        val request = http.newRequest(path = "/me", method = "GET", bearerToken = token)
        return executor.execute(request) { text ->
            val account = gson.fromJson(text, AccountDto::class.java)
                ?: throw ApiException.Server(null, "empty account response")
            account.toDomain()
        }
    }

    override fun logout(token: String) {
        val request = http.newRequest(path = "/auth/logout", method = "POST", bearerToken = token)
        executor.execute(request) { /* 204: no content */ }
    }

    private fun executeSession(request: Request): Pair<User, String> =
        executor.execute(request) { text ->
            val session = gson.fromJson(text, AuthSessionDto::class.java)
                ?: throw ApiException.Server(null, "empty auth response")
            session.account.toDomain() to session.token
        }

    private fun AccountDto.toDomain() = User(
        id = id,
        email = email,
        role = UserRole.fromWire(role),
        createdAt = createdAt,
        updatedAt = updatedAt,
    )
}
