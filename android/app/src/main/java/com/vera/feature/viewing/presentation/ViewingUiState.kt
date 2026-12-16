package com.vera.feature.viewing.presentation

import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.PlaybackSource
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.domain.PlaybackStatus
import com.vera.feature.viewing.domain.SessionStatus
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingSession
import com.vera.feature.viewing.playback.ClockEstimate

/**
 * The step of the "watch together" flow that the screen is currently showing.
 *
 * The flow is a single view: the organiser creates a session for the room's
 * selected film, pays for it in the simulator, confirms it, and starts it. Every
 * step maps to one backend call, and each is retryable on its own.
 */
enum class WatchStep {
    /** Choosing/creating a session for the room's current film selection. */
    Preparing,

    /** The session exists and its payment is being made. */
    Paying,

    /** Waiting for the organiser to confirm the (paid) payment. */
    Confirming,

    /** The session is ready and can be started. */
    Ready,

    /** The session is running. */
    Watching,

    /** The session ended, was cancelled or expired. */
    Finished,
}

/** The realtime connection state of the watching session's playback channel. */
enum class PlaybackConnection {
    /** No channel is open (the session is not being watched). */
    Idle,

    /** The channel is live; events are being received. */
    Connected,

    /** The channel dropped and is being re-established. */
    Reconnecting,
}

/**
 * The playback state of the watching session. It mirrors the server's
 * authoritative state; the local player only renders it and applies the
 * synchronizer's decisions, so this state never advances on its own.
 */
data class PlaybackUiState(
    /** The full server snapshot: status, anchor position, revision, controller. */
    val server: PlaybackState? = null,
    /** The authenticated URL and headers of the session's video. */
    val source: PlaybackSource? = null,
    /**
     * The best estimate of the local/server clock offset, derived from the
     * measured round trips of the snapshot fetches. It is the synchronizer's
     * [ClockEstimate.INVALID] until a trustworthy sample has been taken, so the
     * renderer knows whether a soft (speed) correction is safe.
     */
    val clock: ClockEstimate = ClockEstimate.INVALID,
    val connection: PlaybackConnection = PlaybackConnection.Idle,
    val isLoading: Boolean = false,
    val error: ViewingError? = null,
) {
    /** The playback status, or [PlaybackStatus.Unknown] before the first snapshot. */
    val status: PlaybackStatus get() = server?.status ?: PlaybackStatus.Unknown

    /** The server revision the client has applied; commands carry it. */
    val revision: Long get() = server?.revision ?: 0

    /** The account allowed to command playback (the organiser). */
    val controllerId: String? get() = server?.controllerId

    /** True once the video source is resolved and the player can start. */
    val isReady: Boolean get() = source != null
}

/**
 * The state that drives the viewing + billing screen for one room.
 *
 * [isOwner] gates the organiser-only actions (create/pay/confirm/start/end); a
 * regular member only sees the session and may join it.
 */
data class ViewingUiState(
    val roomId: String = "",
    val currentUserId: String = "",
    val selectionContentId: String? = null,
    /** The selected film's title, resolved from the public catalog; null until known. */
    val selectionTitle: String? = null,
    val selectionVersion: Long = 0,
    val territory: String = "",
    val sessions: List<ViewingSession> = emptyList(),
    val session: ViewingSession? = null,
    val payment: Payment? = null,
    val step: WatchStep = WatchStep.Preparing,
    val isBusy: Boolean = false,
    val error: ViewingError? = null,
    val isJoined: Boolean = false,
    val playback: PlaybackUiState = PlaybackUiState(),
) {
    /** True when the signed-in account organises the current session. */
    val isOrganizer: Boolean
        get() = session != null && session.organizerId == currentUserId

    /** True when the room's selected film can become a session. */
    val canCreate: Boolean get() = selectionContentId != null && !isBusy

    /** True when the signed-in account may command playback of the session. */
    val controlsPlayback: Boolean
        get() = playback.controllerId != null && playback.controllerId == currentUserId

    /**
     * True when the watching session is showing the player: an active session
     * both organiser and participants watch, and a resolved video source.
     */
    val showsPlayer: Boolean
        get() = session?.status == SessionStatus.Active && playback.isReady
}
