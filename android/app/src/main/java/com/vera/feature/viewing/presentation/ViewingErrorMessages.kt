package com.vera.feature.viewing.presentation

import com.vera.feature.viewing.domain.PlaybackConflict
import com.vera.feature.viewing.domain.ViewingError

/**
 * Turns a domain [ViewingError] into a short, user-facing message. It never
 * exposes backend internals or raw error strings.
 */
fun ViewingError.toUserMessage(): String = when (this) {
    ViewingError.NoSession, ViewingError.Unauthorized ->
        "Your session has expired. Please sign in again."
    ViewingError.NotFound ->
        "This viewing session is not available. It may have been removed."
    ViewingError.Forbidden ->
        "Only the session organiser can do that."
    ViewingError.Network ->
        "Cannot reach the server. Check your connection and try again."
    ViewingError.Server ->
        "Something went wrong on the server. Please try again."
    is PlaybackConflict ->
        "The playback state changed. It has been refreshed."
    is ViewingError.Conflict -> when (code) {
        "payment_not_linked" -> "No payment is linked to this session yet."
        "payment_mismatch" -> "The payment does not belong to this session."
        "payment_not_paid" -> "The payment has not been confirmed as paid yet."
        "session_expired" -> "This session has expired. Create a new one."
        "invalid_transition" -> "This session cannot move to that state right now."
        "participant_limit" -> "This session has reached its viewer limit."
        "session_not_joinable" -> "This session does not accept viewers right now."
        else -> "The session is not in the right state for that yet."
    }
    is ViewingError.Validation -> when (code) {
        "content_unavailable" -> "The selected film is not ready to watch."
        "license_unavailable" -> "The selected film is not licensed for this session."
        "invalid_input" -> "Check the session details and try again."
        else -> "Please check your input and try again."
    }
}
