package com.vera.feature.cinemaroom.presentation

import com.vera.feature.cinemaroom.domain.CinemaRoomError

/**
 * Turns a domain [CinemaRoomError] into a short, user-facing message. It never
 * exposes backend internals or raw error strings: internal codes and server
 * messages are collapsed into a friendly sentence, and only a couple of known
 * validation codes get a more specific phrasing.
 */
fun CinemaRoomError.toUserMessage(): String = when (this) {
    CinemaRoomError.NoSession, CinemaRoomError.Unauthorized ->
        "Your session has expired. Please sign in again."
    CinemaRoomError.NotFound ->
        "This cinema room is not available. It may have been removed, or you are not a member."
    CinemaRoomError.Forbidden ->
        "You do not have permission to do that in this cinema room."
    CinemaRoomError.Network ->
        "Cannot reach the server. Check your connection and try again."
    CinemaRoomError.Server ->
        "Something went wrong on the server. Please try again."
    is CinemaRoomError.Validation -> when (code) {
        "invalid_name" -> "Enter a room name (up to 100 characters)."
        "invalid_code" -> "Enter a valid invite code."
        // The concrete causes the backend can return for a film selection (or a
        // film-manager change). They are surfaced truthfully instead of being
        // collapsed into a generic "check your input": the user needs to know
        // whether the room is busy, the film is unavailable, or the role change
        // was refused.
        "session_active" -> "The film cannot be changed while a viewing session is in progress."
        "content_unavailable" -> "That film is not available in the catalog."
        "not_delegatable" -> "That member cannot be assigned as the film manager."
        "member_not_found" -> "That account is not a member of this room."
        else -> "Please check your input and try again."
    }
}
