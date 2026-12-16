package com.vera.feature.auth.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.vera.core.network.AuthTrace
import com.vera.feature.auth.domain.AuthError
import com.vera.feature.auth.domain.AuthRepository
import com.vera.feature.auth.domain.AuthResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

// AUTH-TRACE: identifies which UI entry point started a submit, so a duplicated
// submission can be told apart from a re-issue from a different handler.
enum class AuthSubmitSource { Button, Ime, Unknown }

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
    fun submit() = submit(AuthSubmitSource.Unknown)

    // AUTH-TRACE: overload that records which UI entry point (Button or Ime) fired
    // this submission. Defaults keep existing callers/tests source-compatible.
    fun submit(source: AuthSubmitSource) {
        val current = _uiState.value as? AuthUiState.SignedOut ?: return
        val form = current.form
        if (!form.canSubmit) {
            // AUTH-TRACE: a submit that reached the ViewModel while another request
            // is already running (isSubmitting) is the signal of a re-send.
            AuthTrace.log(
                "vm.submitIgnored",
                "source" to source,
                "reason" to "canSubmit=false",
                "isSubmitting" to form.isSubmitting,
            )
            return
        }

        val id = AuthTrace.nextId("submit") // AUTH-TRACE: unique per submission.
        AuthTrace.log(
            "vm.submitStart",
            "id" to id,
            "source" to source,
            "mode" to form.mode,
        )
        _uiState.value = AuthUiState.SignedOut(form.copy(isSubmitting = true, error = null))
        viewModelScope.launch {
            val result = try {
                when (form.mode) {
                    AuthMode.Login -> repository.login(form.email.trim(), form.password)
                    AuthMode.Register -> repository.register(form.email.trim(), form.password)
                }
            } catch (cancel: CancellationException) {
                // AUTH-TRACE: the coroutine (and therefore the in-flight call) was
                // cancelled. This is logged and then rethrown unchanged — never
                // swallowed.
                AuthTrace.log("vm.submitCancelled", "id" to id, "source" to source)
                throw cancel
            } catch (_: Exception) {
                // Defense in depth: never let an unexpected failure escape the
                // coroutine and terminate the app.
                AuthResult.Failure(AuthError.Server)
            }
            AuthTrace.log("vm.submitEnd", "id" to id, "source" to source, "result" to (result::class.simpleName))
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

    // AUTH-TRACE: logs ViewModel destruction. A new instance after this line means
    // the screen/Activity was recreated, which resets the submit guard.
    override fun onCleared() {
        AuthTrace.log("vm.cleared", "instance" to System.identityHashCode(this))
        super.onCleared()
    }
}
