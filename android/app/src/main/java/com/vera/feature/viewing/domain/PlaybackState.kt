package com.vera.feature.viewing.domain

import java.time.Instant

/**
 * The server-authoritative playback state of an active viewing session, as
 * reported by the backend's viewing module. It is the single source of truth for
 * what the group should be watching: the client never decides play/pause or the
 * position itself, it only reconciles the local player to this state.
 *
 * [serverTime] and [updatedAt] are server timestamps; the client estimates the
 * server clock from them rather than trusting the device clock. [revision] is a
 * strict, gap-free version used as an optimistic-concurrency token for commands.
 * [controllerId] is the account allowed to command playback (the organiser for
 * this stage); a non-controller sees the state but cannot change it.
 */
data class PlaybackState(
    val sessionId: String,
    val status: PlaybackStatus,
    /** The anchor position in milliseconds. */
    val positionMs: Long,
    /** The position the server state implies at [serverTime]. */
    val expectedPositionMs: Long,
    /** The server time of this snapshot, used to estimate the clock offset. */
    val serverTime: Instant,
    /** The server-time anchor for [positionMs]. */
    val updatedAt: Instant,
    /** The monotonic version used for optimistic concurrency. */
    val revision: Long,
    /** The account allowed to command playback. */
    val controllerId: String?,
) {
    /** True when the caller (given their account id) may command playback. */
    fun isControlledBy(accountId: String): Boolean = controllerId == accountId
}

/** The playback status of a session. Binary by design: a group watch plays or pauses. */
enum class PlaybackStatus(val wire: String) {
    Playing("playing"),
    Paused("paused"),

    /** An unrecognised state; the UI treats it as "not playing". */
    Unknown("");

    val isPlaying: Boolean get() = this == Playing

    companion object {
        fun fromWire(value: String?): PlaybackStatus =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/**
 * Where and how a media player should fetch a session's video.
 *
 * It carries the absolute URL and the authentication headers separately, so the
 * player can add the bearer token to the request without the screen handling the
 * raw token. The URL is never logged and never written into UI state.
 */
data class PlaybackSource(
    val url: String,
    /** Request headers the player must send, including the authorization header. */
    val headers: Map<String, String>,
)
