package com.vera.feature.auth.presentation

import com.vera.feature.auth.domain.AuthError
import com.vera.feature.auth.domain.AuthResult
import com.vera.feature.auth.domain.NetworkDiagnostic
import com.vera.feature.auth.domain.User
import com.vera.feature.auth.presentation.FakeAuthRepository.Companion.SAMPLE_USER
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/**
 * JVM unit tests for the auth state machine. They use the real ViewModel with a
 * fake repository, so no Android framework or network is involved.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class AuthViewModelTest {

    private val dispatcher = StandardTestDispatcher()

    @Before
    fun setUp() {
        Dispatchers.setMain(dispatcher)
    }

    @After
    fun tearDown() {
        Dispatchers.resetMain()
    }

    private fun viewModel(restore: AuthResult = AuthResult.Failure(AuthError.NoSession)):
        Pair<AuthViewModel, FakeAuthRepository> {
        val repo = FakeAuthRepository(restoreResult = restore)
        return AuthViewModel(repo) to repo
    }

    @Test
    fun `no stored session starts signed out on login form`() = runTest(dispatcher) {
        val (vm, _) = viewModel(restore = AuthResult.Failure(AuthError.NoSession))
        advanceUntilIdle()

        val state = vm.uiState.value
        assertTrue("expected SignedOut, was $state", state is AuthUiState.SignedOut)
        assertEquals(AuthMode.Login, (state as AuthUiState.SignedOut).form.mode)
    }

    @Test
    fun `valid stored session restores to signed in`() = runTest(dispatcher) {
        val (vm, _) = viewModel(restore = AuthResult.Success(SAMPLE_USER))
        advanceUntilIdle()

        val state = vm.uiState.value
        assertTrue("expected SignedIn, was $state", state is AuthUiState.SignedIn)
        assertEquals(SAMPLE_USER, (state as AuthUiState.SignedIn).user)
    }

    @Test
    fun `temporary network failure keeps a retryable state`() = runTest(dispatcher) {
        val networkError = AuthError.Network(NetworkDiagnostic.from(java.io.IOException("boom")))
        val (vm, _) = viewModel(restore = AuthResult.Failure(networkError))
        advanceUntilIdle()

        val state = vm.uiState.value
        assertTrue("expected SessionCheckFailed, was $state", state is AuthUiState.SessionCheckFailed)
        assertEquals(networkError, (state as AuthUiState.SessionCheckFailed).error)
    }

    @Test
    fun `rejected stored token clears to signed out`() = runTest(dispatcher) {
        val (vm, _) = viewModel(restore = AuthResult.Failure(AuthError.Unauthorized))
        advanceUntilIdle()

        assertTrue(vm.uiState.value is AuthUiState.SignedOut)
    }

    @Test
    fun `successful login moves to signed in`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Failure(AuthError.NoSession),
            loginResult = AuthResult.Success(SAMPLE_USER),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.onEmailChanged("user@example.com")
        vm.onPasswordChanged("secret-password")
        vm.submit()
        advanceUntilIdle()

        assertEquals(SAMPLE_USER, (vm.uiState.value as AuthUiState.SignedIn).user)
        assertEquals("user@example.com", repo.lastLoginEmail)
    }

    @Test
    fun `successful registration moves to signed in`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Failure(AuthError.NoSession),
            registerResult = AuthResult.Success(SAMPLE_USER),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.setMode(AuthMode.Register)
        vm.onEmailChanged("new@example.com")
        vm.onPasswordChanged("secret-password")
        vm.submit()
        advanceUntilIdle()

        assertEquals(SAMPLE_USER, (vm.uiState.value as AuthUiState.SignedIn).user)
        assertEquals("new@example.com", repo.lastRegisterEmail)
    }

    @Test
    fun `wrong credentials keep the form and show the error`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Failure(AuthError.NoSession),
            loginResult = AuthResult.Failure(AuthError.Unauthorized),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.onEmailChanged("user@example.com")
        vm.onPasswordChanged("wrong-password")
        vm.submit()
        advanceUntilIdle()

        val state = vm.uiState.value as AuthUiState.SignedOut
        assertEquals(AuthError.Unauthorized, state.form.error)
        // The email the user typed is preserved so it does not have to be retyped.
        assertEquals("user@example.com", state.form.email)
        assertFalse(state.form.isSubmitting)
    }

    @Test
    fun `registering an existing email reports a validation error`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Failure(AuthError.NoSession),
            registerResult = AuthResult.Failure(AuthError.Validation("email_taken", "email is already registered")),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.setMode(AuthMode.Register)
        vm.onEmailChanged("taken@example.com")
        vm.onPasswordChanged("secret-password")
        vm.submit()
        advanceUntilIdle()

        val state = vm.uiState.value as AuthUiState.SignedOut
        assertEquals("email_taken", (state.form.error as AuthError.Validation).code)
    }

    @Test
    fun `submit is ignored when fields are blank`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(restoreResult = AuthResult.Failure(AuthError.NoSession))
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.onEmailChanged("   ")
        vm.onPasswordChanged("")
        vm.submit()
        advanceUntilIdle()

        assertEquals(null, repo.lastLoginEmail)
        assertTrue(vm.uiState.value is AuthUiState.SignedOut)
    }

    @Test
    fun `logout revokes the session and returns to login`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(restoreResult = AuthResult.Success(SAMPLE_USER))
        val vm = AuthViewModel(repo)
        advanceUntilIdle()
        assertTrue(vm.uiState.value is AuthUiState.SignedIn)

        vm.logout()
        advanceUntilIdle()

        assertEquals(1, repo.logoutCalls)
        val state = vm.uiState.value
        assertTrue(state is AuthUiState.SignedOut)
        assertEquals(AuthMode.Login, (state as AuthUiState.SignedOut).form.mode)
    }

    @Test
    fun `changing mode clears the previous error`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Failure(AuthError.NoSession),
            loginResult = AuthResult.Failure(AuthError.Unauthorized),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.onEmailChanged("user@example.com")
        vm.onPasswordChanged("whatever1")
        vm.submit()
        advanceUntilIdle()
        assertTrue((vm.uiState.value as AuthUiState.SignedOut).form.error != null)

        vm.setMode(AuthMode.Register)
        assertEquals(null, (vm.uiState.value as AuthUiState.SignedOut).form.error)
        assertEquals(AuthMode.Register, (vm.uiState.value as AuthUiState.SignedOut).form.mode)
    }

    @Test
    fun `unexpected failure during submit becomes a server error, not a crash`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Failure(AuthError.NoSession),
            loginThrows = IllegalStateException("NetworkOnMainThreadException-like failure"),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        vm.onEmailChanged("user@example.com")
        vm.onPasswordChanged("secret-password")
        vm.submit()
        advanceUntilIdle()

        val state = vm.uiState.value as AuthUiState.SignedOut
        assertEquals(AuthError.Server, state.form.error)
        assertFalse(state.form.isSubmitting)
    }

    @Test
    fun `unexpected failure during restore becomes SessionCheckFailed, not a crash`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreThrows = RuntimeException("unexpected"),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()

        val state = vm.uiState.value
        assertTrue("expected SessionCheckFailed, was $state", state is AuthUiState.SessionCheckFailed)
        assertEquals(AuthError.Server, (state as AuthUiState.SessionCheckFailed).error)
    }

    @Test
    fun `unexpected failure during logout still returns to sign-in`() = runTest(dispatcher) {
        val repo = FakeAuthRepository(
            restoreResult = AuthResult.Success(SAMPLE_USER),
            logoutThrows = RuntimeException("unexpected"),
        )
        val vm = AuthViewModel(repo)
        advanceUntilIdle()
        assertTrue(vm.uiState.value is AuthUiState.SignedIn)

        vm.logout()
        advanceUntilIdle()

        assertTrue(vm.uiState.value is AuthUiState.SignedOut)
    }
}
