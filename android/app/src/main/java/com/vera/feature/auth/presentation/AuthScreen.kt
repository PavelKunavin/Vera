package com.vera.feature.auth.presentation

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp

/**
 * The signed-out screen: a single form that switches between login and
 * registration. It is stateless — everything it renders comes from [form] and
 * every interaction is reported through the callbacks, so the screen can be
 * previewed and reasoned about in isolation from the ViewModel.
 */
@Composable
fun AuthScreen(
    form: AuthFormState,
    onEmailChange: (String) -> Unit,
    onPasswordChange: (String) -> Unit,
    onSubmit: () -> Unit,
    onToggleMode: (AuthMode) -> Unit,
    modifier: Modifier = Modifier,
    // AUTH-TRACE: distinguishes the UI entry point so a duplicated registration
    // can be attributed. Default preserves existing call sites (e.g. previews).
    onSubmitSource: (AuthSubmitSource) -> Unit = { onSubmit() },
    // AUTH-TRACE: debug-only "copy diagnostic journal" action. Null (the default)
    // hides the button, so previews and release builds are unaffected.
    onCopyDiagnostics: (() -> Unit)? = null,
) {
    var passwordVisible by remember { mutableStateOf(false) }

    Box(
        modifier = modifier
            .fillMaxSize()
            .imePadding(),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .widthIn(max = 420.dp)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 24.dp, vertical = 32.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text(
                text = "Vera",
                style = MaterialTheme.typography.headlineLarge,
                fontWeight = FontWeight.SemiBold,
                color = MaterialTheme.colorScheme.primary,
            )
            Spacer(Modifier.height(8.dp))
            Text(
                text = when (form.mode) {
                    AuthMode.Login -> "Sign in to continue"
                    AuthMode.Register -> "Create your account"
                },
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
            )

            Spacer(Modifier.height(32.dp))

            OutlinedTextField(
                value = form.email,
                onValueChange = onEmailChange,
                label = { Text("Email") },
                singleLine = true,
                enabled = !form.isSubmitting,
                keyboardOptions = KeyboardOptions(
                    keyboardType = KeyboardType.Email,
                    imeAction = ImeAction.Next,
                ),
                modifier = Modifier.fillMaxWidth(),
            )

            Spacer(Modifier.height(16.dp))

            OutlinedTextField(
                value = form.password,
                onValueChange = onPasswordChange,
                label = { Text("Password") },
                singleLine = true,
                enabled = !form.isSubmitting,
                visualTransformation = if (passwordVisible) {
                    androidx.compose.ui.text.input.VisualTransformation.None
                } else {
                    PasswordVisualTransformation()
                },
                keyboardOptions = KeyboardOptions(
                    keyboardType = KeyboardType.Password,
                    imeAction = ImeAction.Done,
                ),
                keyboardActions = KeyboardActions(onDone = { onSubmitSource(AuthSubmitSource.Ime) }),
                trailingIcon = {
                    TextButton(onClick = { passwordVisible = !passwordVisible }) {
                        Text(if (passwordVisible) "Hide" else "Show")
                    }
                },
                modifier = Modifier.fillMaxWidth(),
            )

            if (form.error != null) {
                Spacer(Modifier.height(16.dp))
                Text(
                    text = form.error.toUserMessage(),
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.error,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.fillMaxWidth(),
                )
                form.error.toDebugDiagnostic()?.let { diagnostic ->
                    Spacer(Modifier.height(8.dp))
                    Text(
                        text = diagnostic,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            Spacer(Modifier.height(24.dp))

            Button(
                onClick = { onSubmitSource(AuthSubmitSource.Button) },
                enabled = form.canSubmit,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(52.dp),
            ) {
                if (form.isSubmitting) {
                    CircularProgressIndicator(
                        modifier = Modifier.height(20.dp),
                        strokeWidth = 2.dp,
                        color = MaterialTheme.colorScheme.onPrimary,
                    )
                } else {
                    Text(
                        text = when (form.mode) {
                            AuthMode.Login -> "Sign in"
                            AuthMode.Register -> "Sign up"
                        },
                    )
                }
            }

            Spacer(Modifier.height(12.dp))

            TextButton(
                onClick = {
                    onToggleMode(
                        when (form.mode) {
                            AuthMode.Login -> AuthMode.Register
                            AuthMode.Register -> AuthMode.Login
                        },
                    )
                },
                enabled = !form.isSubmitting,
            ) {
                Text(
                    text = when (form.mode) {
                        AuthMode.Login -> "No account? Create one"
                        AuthMode.Register -> "Already have an account? Sign in"
                    },
                )
            }

            // AUTH-TRACE: debug-only affordance to copy the on-device journal to
            // the clipboard, so the event sequence can be retrieved without
            // Logcat. Remove together with AuthTrace.
            if (onCopyDiagnostics != null) {
                Spacer(Modifier.height(24.dp))
                var copied by remember { mutableStateOf(false) }
                TextButton(
                    onClick = {
                        onCopyDiagnostics()
                        copied = true
                    },
                ) {
                    Text(if (copied) "Diagnostic journal copied" else "Copy diagnostic journal")
                }
            }
        }
    }
}
