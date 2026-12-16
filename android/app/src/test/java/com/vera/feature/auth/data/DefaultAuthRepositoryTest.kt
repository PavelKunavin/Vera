package com.vera.feature.auth.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthError
import com.vera.feature.auth.domain.AuthResult
import com.vera.feature.auth.domain.NetworkDiagnostics
import com.vera.feature.auth.domain.NetworkFailureKind
import com.vera.feature.auth.presentation.FakeTokenStorage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM unit tests for the repository's token lifecycle and error mapping: the
 * behaviour the UI depends on but which the fake-repository tests cannot verify.
 */
class DefaultAuthRepositoryTest {

    private fun repo(
        remote: FakeAuthRemoteDataSource = FakeAuthRemoteDataSource(),
        storage: FakeTokenStorage = FakeTokenStorage(),
    ) = DefaultAuthRepository(remote = remote, tokenStorage = storage)

    @Test
    fun `login stores the returned token`() = runTest {
        val storage = FakeTokenStorage()
        val remote = FakeAuthRemoteDataSource().apply { loginResult = FakeAuthRemoteDataSource.SAMPLE_USER to "tok-123" }
        val result = repo(remote, storage).login("user@example.com", "secret-pass")

        assertTrue(result is AuthResult.Success)
        assertEquals("tok-123", storage.current())
    }

    @Test
    fun `register stores the returned token`() = runTest {
        val storage = FakeTokenStorage()
        val remote = FakeAuthRemoteDataSource().apply { registerResult = FakeAuthRemoteDataSource.SAMPLE_USER to "tok-reg" }
        val result = repo(remote, storage).register("new@example.com", "secret-pass")

        assertTrue(result is AuthResult.Success)
        assertEquals("tok-reg", storage.current())
    }

    @Test
    fun `restore without a stored token reports NoSession`() = runTest {
        val storage = FakeTokenStorage(initialToken = null)
        val result = repo(storage = storage).restoreSession()

        assertEquals(AuthResult.Failure(AuthError.NoSession), result)
    }

    @Test
    fun `restore with a valid token succeeds`() = runTest {
        val storage = FakeTokenStorage(initialToken = "good-token")
        val remote = FakeAuthRemoteDataSource().apply { meResult = FakeAuthRemoteDataSource.SAMPLE_USER }
        val result = repo(remote, storage).restoreSession()

        assertTrue(result is AuthResult.Success)
        assertEquals("good-token", storage.current())
    }

    @Test
    fun `restore on 401 clears the token`() = runTest {
        val storage = FakeTokenStorage(initialToken = "stale-token")
        val remote = FakeAuthRemoteDataSource().apply {
            meError = ApiException.Unauthorized(code = "unauthorized", message = "invalid or expired session")
        }
        val result = repo(remote, storage).restoreSession()

        assertEquals(AuthResult.Failure(AuthError.Unauthorized), result)
        assertNull(storage.current())
    }

    @Test
    fun `restore on a network error keeps the token`() = runTest {
        val storage = FakeTokenStorage(initialToken = "good-token")
        val remote = FakeAuthRemoteDataSource().apply {
            meError = ApiException.Network("timeout")
        }
        val result = repo(remote, storage).restoreSession()

        assertTrue(result is AuthResult.Failure)
        assertTrue((result as AuthResult.Failure).error is AuthError.Network)
        assertEquals("good-token", storage.current())
    }

    @Test
    fun `login network failure preserves the original IOException cause`() = runTest {
        val ioCause = java.net.ConnectException("Connection refused")
        val remote = FakeAuthRemoteDataSource().apply {
            loginError = ApiException.Network("Connection refused", ioCause)
        }
        val result = repo(remote = remote).login("user@example.com", "secret-pass")

        val error = (result as AuthResult.Failure).error
        assertTrue("expected Network, was $error", error is AuthError.Network)
        // The very same transport exception is retained, not a copy or null.
        assertSame(ioCause, (error as AuthError.Network).cause)
        assertEquals("ConnectException", error.diagnostic.exceptionType)
    }

    @Test
    fun `network failure is reported to the diagnostics sink without a body`() = runTest {
        val logged = mutableListOf<Pair<NetworkFailureKind, String>>()
        val diagnostics = NetworkDiagnostics { diagnostic, _ ->
            logged += diagnostic.kind to diagnostic.exceptionType
        }
        val cause = java.net.SocketTimeoutException("connect timed out")
        val remote = FakeAuthRemoteDataSource().apply {
            loginError = ApiException.Network("connect timed out", cause)
        }
        val repository = DefaultAuthRepository(
            remote = remote,
            tokenStorage = FakeTokenStorage(),
            diagnostics = diagnostics,
        )

        repository.login("user@example.com", "secret-pass")

        assertEquals(listOf(NetworkFailureKind.Timeout to "SocketTimeoutException"), logged)
    }

    @Test
    fun `diagnostics sink is not called for a successful login`() = runTest {
        var calls = 0
        val diagnostics = NetworkDiagnostics { _, _ -> calls++ }
        val repository = DefaultAuthRepository(
            remote = FakeAuthRemoteDataSource(),
            tokenStorage = FakeTokenStorage(),
            diagnostics = diagnostics,
        )

        repository.login("user@example.com", "secret-pass")

        assertEquals(0, calls)
    }

    @Test
    fun `logout clears the token even when the backend call fails`() = runTest {
        val storage = FakeTokenStorage(initialToken = "good-token")
        val remote = FakeAuthRemoteDataSource().apply {
            logoutError = ApiException.Network("offline")
        }
        repo(remote, storage).logout()

        assertEquals(1, remote.logoutCalls)
        assertNull(storage.current())
    }

    @Test
    fun `logout with no stored token is a no-op`() = runTest {
        val storage = FakeTokenStorage(initialToken = null)
        val remote = FakeAuthRemoteDataSource()
        repo(remote, storage).logout()

        assertEquals(0, remote.logoutCalls)
        assertNull(storage.current())
    }

    @Test
    fun `register conflict is surfaced as a validation error with its code`() = runTest {
        val remote = FakeAuthRemoteDataSource().apply {
            registerError = ApiException.Validation(code = "email_taken", message = "email is already registered")
        }
        val result = repo(remote = remote).register("taken@example.com", "secret-pass")

        val failure = result as AuthResult.Failure
        assertEquals(AuthError.Validation(code = "email_taken", message = "email is already registered"), failure.error)
    }

    @Test
    fun `login with wrong credentials is unauthorized`() = runTest {
        val remote = FakeAuthRemoteDataSource().apply {
            loginError = ApiException.Unauthorized(code = "invalid_credentials", message = "invalid email or password")
        }
        val result = repo(remote = remote).login("user@example.com", "wrong")

        assertEquals(AuthResult.Failure(AuthError.Unauthorized), result)
    }

    @Test
    fun `server error maps to AuthError Server`() = runTest {
        val remote = FakeAuthRemoteDataSource().apply {
            loginError = ApiException.Server(code = "internal_error", message = "internal server error")
        }
        val result = repo(remote = remote).login("user@example.com", "secret-pass")

        assertEquals(AuthResult.Failure(AuthError.Server), result)
    }

    @Test
    fun `unexpected runtime failure on login does not propagate`() = runTest {
        val remote = FakeAuthRemoteDataSource().apply {
            loginError = IllegalStateException("unexpected")
        }
        val result = repo(remote = remote).login("user@example.com", "secret-pass")

        assertEquals(AuthResult.Failure(AuthError.Server), result)
    }

    @Test
    fun `unexpected runtime failure on register does not propagate`() = runTest {
        val remote = FakeAuthRemoteDataSource().apply {
            registerError = RuntimeException("unexpected")
        }
        val result = repo(remote = remote).register("new@example.com", "secret-pass")

        assertEquals(AuthResult.Failure(AuthError.Server), result)
    }

    @Test
    fun `unexpected runtime failure on restore does not propagate`() = runTest {
        val storage = FakeTokenStorage(initialToken = "good-token")
        val remote = FakeAuthRemoteDataSource().apply {
            meError = IllegalStateException("unexpected")
        }
        val result = repo(remote, storage).restoreSession()

        assertEquals(AuthResult.Failure(AuthError.Server), result)
        // The token is preserved: the failure was not an authentication rejection.
        assertEquals("good-token", storage.current())
    }

    @Test
    fun `cancellation during login is rethrown, not mapped to an error`() = runTest {
        val cancellation = CancellationException("cancelled")
        val remote = FakeAuthRemoteDataSource().apply { loginError = cancellation }

        val thrown = runCatching { repo(remote = remote).login("user@example.com", "secret-pass") }

        assertTrue("expected a thrown CancellationException, was $thrown", thrown.isFailure)
        assertTrue(
            "cancellation must not be converted into an AuthError, was ${thrown.exceptionOrNull()}",
            thrown.exceptionOrNull() is CancellationException,
        )
    }

    @Test
    fun `cancellation during restore is rethrown and keeps the token`() = runTest {
        val cancellation = CancellationException("cancelled")
        val storage = FakeTokenStorage(initialToken = "good-token")
        val remote = FakeAuthRemoteDataSource().apply { meError = cancellation }

        val thrown = runCatching { repo(remote, storage).restoreSession() }

        assertTrue("expected a thrown CancellationException, was $thrown", thrown.isFailure)
        assertTrue(
            "cancellation must not be converted into an AuthError, was ${thrown.exceptionOrNull()}",
            thrown.exceptionOrNull() is CancellationException,
        )
        assertEquals("good-token", storage.current())
    }
}
