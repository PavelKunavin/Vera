package com.vera.feature.auth.presentation

import com.vera.feature.auth.domain.AuthError
import com.vera.feature.auth.domain.User

/** Which form the signed-out screen is currently showing. */
enum class AuthMode { Login, Register }

/**
 * The single immutable state that drives the whole auth feature UI. The
 * ViewModel owns the only instance of it; Compose observes it as a StateFlow.
 *
 * It is a sealed hierarchy because the app is always in exactly one of these
 * phases, and each phase carries only the data it needs.
 */
sealed interface AuthUiState {

    /** Startup: checking for a stored token / validating it with the backend. */
    data object RestoringSession : AuthUiState

    /**
     * The stored token could not be validated because of a temporary problem
     * (for example the backend is unreachable). The token is kept; the screen
     * offers a retry without forcing the user to type credentials again.
     */
    data class SessionCheckFailed(val error: AuthError) : AuthUiState

    /** No valid session: show the login/register form. */
    data class SignedOut(val form: AuthFormState) : AuthUiState

    /** A valid session exists: show the authenticated screen. */
    data class SignedIn(val user: User) : AuthUiState
}

/**
 * Editable state of the sign-in / sign-up form. Kept separate from the rest of
 * the hierarchy so typing does not disturb the session phase.
 */
data class AuthFormState(
    val mode: AuthMode = AuthMode.Login,
    val email: String = "",
    val password: String = "",
    val isSubmitting: Boolean = false,
    val error: AuthError? = null,
) {
    /** Submit is allowed only when both fields are non-blank and not already busy. */
    val canSubmit: Boolean
        get() = email.isNotBlank() && password.isNotBlank() && !isSubmitting
}
