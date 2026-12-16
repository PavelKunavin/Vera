package com.vera.feature.auth.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthError
import com.vera.feature.auth.domain.AuthRepository
import com.vera.feature.auth.domain.AuthResult
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.auth.domain.NetworkDiagnostic
import com.vera.feature.auth.domain.NetworkDiagnostics
import com.vera.feature.auth.domain.User
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Default [AuthRepository].
 *
 * It owns the interaction between the remote data source and the encrypted
 * token storage, and translates the transport-level [ApiException]s into the
 * Android-independent [AuthError]s. It contains no UI concerns and can be
 * unit-tested with fakes for both collaborators.
 *
 * Every operation runs on [ioDispatcher] (network via OkHttp and Keystore /
 * SharedPreferences access are all blocking), so callers — notably the
 * ViewModel, whose scope dispatches on the main thread — never perform blocking
 * I/O on the UI thread.
 */
class DefaultAuthRepository(
    private val remote: AuthRemoteDataSource,
    private val tokenStorage: AuthTokenStorage,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
    private val diagnostics: NetworkDiagnostics = NetworkDiagnostics.NoOp,
) : AuthRepository {

    override suspend fun register(email: String, password: String): AuthResult =
        runAuth { remote.register(email, password) }

    override suspend fun login(email: String, password: String): AuthResult =
        runAuth { remote.login(email, password) }

    override suspend fun restoreSession(): AuthResult = withContext(ioDispatcher) {
        val token = tokenStorage.load() ?: return@withContext AuthResult.Failure(AuthError.NoSession)
        try {
            AuthResult.Success(remote.me(token))
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (api: ApiException) {
            // A rejected token is dead: clear it so the next launch starts clean.
            if (api is ApiException.Unauthorized) {
                tokenStorage.clear()
            }
            // A transient failure must NOT drop a still-valid token; the user can
            // retry the check while remaining provisionally signed in.
            AuthResult.Failure(api.toAuthError())
        } catch (_: Exception) {
            // An unexpected failure (for example the encrypted store could not be
            // read) must surface as a normal error, never crash the app.
            AuthResult.Failure(AuthError.Server)
        }
    }

    override suspend fun logout() = withContext(ioDispatcher) {
        try {
            val token = tokenStorage.load()
            if (token != null) {
                try {
                    remote.logout(token)
                } catch (cancel: CancellationException) {
                    throw cancel
                } catch (_: Exception) {
                    // Logout must always succeed locally: a failed backend call
                    // (for example offline) must not keep the user signed in, so
                    // the local token is cleared below regardless.
                }
            }
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            // Even reading the stored token failed: fall through to clear it.
        }
        tokenStorage.clear()
    }

    private suspend fun runAuth(block: () -> Pair<User, String>): AuthResult =
        withContext(ioDispatcher) {
            try {
                val (user, token) = block()
                tokenStorage.save(token)
                AuthResult.Success(user)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (api: ApiException) {
                AuthResult.Failure(api.toAuthError())
            } catch (_: Exception) {
                // Any unexpected failure (network stack, JSON, Keystore) becomes a
                // visible error instead of propagating and terminating the app.
                AuthResult.Failure(AuthError.Server)
            }
        }

    private fun ApiException.toAuthError(): AuthError = when (this) {
        is ApiException.Unauthorized -> AuthError.Unauthorized
        is ApiException.Network -> {
            // Preserve the original transport cause and report a safe
            // classification; the UI still renders a single friendly message.
            val networkDiagnostic = NetworkDiagnostic.from(cause)
            diagnostics.log(networkDiagnostic, cause)
            AuthError.Network(diagnostic = networkDiagnostic, cause = cause)
        }
        is ApiException.Validation -> AuthError.Validation(code = code, message = message)
        is ApiException.Server -> AuthError.Server
    }
}
