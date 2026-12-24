package com.vera.feature.auth.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.vera.feature.auth.domain.AuthError
import com.vera.feature.auth.domain.AuthRepository
import com.vera.feature.auth.domain.AuthResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * Owns the auth feature state and exposes it as a [StateFlow] for the UI to
 * collect. All backend work runs in [viewModelScope], so requests are cancelled
 * automatically when the ViewModel is cleared.
 *
 * It depends only on the [AuthRepository] abstraction, which makes the full
 * state machine unit-testable on the JVM without Android or a network.
 */
class AuthViewModel(
    private val repository: AuthRepository,
) : ViewModel() {

    private val _uiState = MutableStateFlow<AuthUiState>(AuthUiState.RestoringSession)
    val uiState: StateFlow<AuthUiState> = _uiState.asStateFlow()

    init {
        restoreSession()
    }

    /** Checks for a stored token and validates it via `GET /me`. */
    fun restoreSession() {
        _uiState.value = AuthUiState.RestoringSession
        viewModelScope.launch {
            val result = try {
                repository.restoreSession()
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                // Defense in depth: an unexpected failure must become a visible
                // state, never an unhandled exception that kills the process.
                AuthResult.Failure(AuthError.Server)
            }
            when (result) {
                is AuthResult.Success ->
                    _uiState.value = AuthUiState.SignedIn(result.user)

                is AuthResult.Failure ->
                    _uiState.value = when (result.error) {
                        // No token at all is the normal first-launch case.
                        AuthError.NoSession -> AuthUiState.SignedOut(AuthFormState())
                        // A rejected token is a normal signed-out state too.
                        AuthError.Unauthorized -> AuthUiState.SignedOut(AuthFormState())
                        // A temporary problem: keep the token and offer a retry.
                        else -> AuthUiState.SessionCheckFailed(result.error)
                    }
            }
        }
    }

    /** Switches the form between login and register, clearing any stale error. */
    fun setMode(mode: AuthMode) {
        updateForm { it.copy(mode = mode, error = null) }
    }

    fun onEmailChanged(email: String) {
        updateForm { it.copy(email = email, error = null) }
    }

    fun onPasswordChanged(password: String) {
        updateForm { it.copy(password = password, error = null) }
    }

    /** Submits the current form for login or registration. */
    fun submit() {
        val current = _uiState.value as? AuthUiState.SignedOut ?: return
        val form = current.form
        if (!form.canSubmit) {
            return
        }

        _uiState.value = AuthUiState.SignedOut(form.copy(isSubmitting = true, error = null))
        viewModelScope.launch {
            val result = try {
                when (form.mode) {
                    AuthMode.Login -> repository.login(form.email.trim(), form.password)
                    AuthMode.Register -> repository.register(form.email.trim(), form.password)
                }
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                // Defense in depth: never let an unexpected failure escape the
                // coroutine and terminate the app.
                AuthResult.Failure(AuthError.Server)
            }
            when (result) {
                is AuthResult.Success -> _uiState.value = AuthUiState.SignedIn(result.user)
                is AuthResult.Failure ->
                    // Return to the form, preserving the typed values so the user
                    // can correct them instead of re-entering everything.
                    _uiState.value = AuthUiState.SignedOut(
                        form.copy(isSubmitting = false, error = result.error),
                    )
            }
        }
    }

    /** Signs out: revokes the backend session, clears the token, shows login. */
    fun logout() {
        viewModelScope.launch {
            try {
                repository.logout()
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                // The repository already clears the local token; even an
                // unexpected failure must not stop the user from returning to the
                // sign-in screen.
            }
            _uiState.value = AuthUiState.SignedOut(AuthFormState())
        }
    }

    private fun updateForm(transform: (AuthFormState) -> AuthFormState) {
        _uiState.update { state ->
            if (state is AuthUiState.SignedOut) {
                AuthUiState.SignedOut(transform(state.form))
            } else {
                state
            }
        }
    }
}
