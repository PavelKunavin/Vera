package com.vera.feature.auth.presentation

import com.vera.BuildConfig
import com.vera.feature.auth.domain.AuthError

/**
 * Turns a domain [AuthError] into a short, user-facing message.
 *
 * The backend messages are deliberately generic (it never reveals whether an
 * email exists), so most validation errors fall back to a single clear sentence;
 * a couple of codes get a more helpful, specific phrasing.
 */
fun AuthError.toUserMessage(): String = when (this) {
    AuthError.NoSession -> ""
    AuthError.Unauthorized ->
        "Incorrect email or password."
    is AuthError.Network ->
        "Cannot reach the server. Check your connection and try again."
    AuthError.Server ->
        "The server is temporarily unavailable. Please try again."
    is AuthError.Validation -> when (code) {
        "email_taken" -> "This email is already registered. Try signing in instead."
        "invalid_email" -> "Enter a valid email address."
        "invalid_password" -> "Password must be 8–128 characters long."
        else -> message ?: "Please check your input and try again."
    }
}

/**
 * A safe, technical description of the failure for **debug builds only**.
 *
 * It surfaces the exception type and the classified transport cause so a
 * developer (or a screenshot from the device, when Logcat is not reachable) can
 * tell a cleartext rejection from a refused connection, a timeout or a DNS
 * failure. It contains only the exception *type* and a fixed, generic
 * description — never credentials, tokens, authorization headers or bodies.
 *
 * Returns null outside debug builds and for errors with nothing extra to show,
 * so the released UI keeps only [toUserMessage].
 */
fun AuthError.toDebugDiagnostic(): String? {
    if (!BuildConfig.DEBUG) return null
    return when (this) {
        is AuthError.Network ->
            "debug: ${diagnostic.kind} (${diagnostic.exceptionType}) — ${diagnostic.detail}"
        else -> null
    }
}

