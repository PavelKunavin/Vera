package com.vera.feature.auth.presentation

import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.vera.feature.auth.domain.User

/**
 * Top-level entry for the auth feature: collects the ViewModel state and shows
 * exactly one screen for it. It is the only place that connects state to UI, so
 * navigation stays a pure function of [AuthUiState].
 */
@Composable
fun AuthRoot(
    viewModel: AuthViewModel,
    modifier: Modifier = Modifier,
    // AUTH-TRACE: debug-only copy action for the on-device journal. Null hides the
    // affordance (release, previews). Remove with AuthTrace.
    onCopyDiagnostics: (() -> Unit)? = null,
    // Content shown for the signed-in state. The default keeps the auth feature's
    // own placeholder, so the auth feature is unchanged when used on its own; the
    // app supplies the real main screen (cinema rooms) here.
    signedInContent: @Composable (User) -> Unit = { user ->
        SignedInScreen(user = user, onLogout = viewModel::logout, modifier = modifier)
    },
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()

    when (val s = state) {
        AuthUiState.RestoringSession ->
            RestoringSessionScreen(modifier = modifier)

        is AuthUiState.SessionCheckFailed ->
            SessionCheckFailedScreen(
                error = s.error,
                onRetry = viewModel::restoreSession,
                onSignInAgain = viewModel::logout,
                modifier = modifier,
            )

        is AuthUiState.SignedOut ->
            AuthScreen(
                form = s.form,
                onEmailChange = viewModel::onEmailChanged,
                onPasswordChange = viewModel::onPasswordChanged,
                onSubmit = viewModel::submit,
                // AUTH-TRACE: forward the real entry point (Button/Ime) to the
                // ViewModel so a duplicated submit is attributable.
                onSubmitSource = viewModel::submit,
                onToggleMode = viewModel::setMode,
                modifier = modifier,
                onCopyDiagnostics = onCopyDiagnostics,
            )

        is AuthUiState.SignedIn ->
            signedInContent(s.user)
    }
}
