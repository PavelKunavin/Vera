package com.vera.feature.viewing.domain

/**
 * The playback contract used by the watching screen. The server is the source of
 * truth: this repository reads the authoritative snapshot and issues commands
 * (play/pause/seek) that the backend validates against the session's controller
 * and current revision.
 *
 * Commands carry the [expectedRevision] the client last applied. A stale command
 * is refused by the backend with a conflict carrying the current state, so the
 * client resynchronises instead of blindly retrying. Commands are optionally
 * idempotent through [idempotencyKey], so a retried command returns the original
 * result rather than applying twice.
 */
interface PlaybackRepository {

    /**
     * GET /viewing-sessions/{sessionId}/playback — the authoritative snapshot.
     *
     * It returns a [PlaybackSnapshot]: the state plus the local timing of the
     * exchange that fetched it, so the caller can estimate the clock offset from
     * a *measured* round trip rather than a simulated one.
     */
    suspend fun getPlayback(sessionId: String): ViewingResult<PlaybackSnapshot>

    /** POST .../playback/play — starts playback. */
    suspend fun play(
        sessionId: String,
        expectedRevision: Long,
        idempotencyKey: String? = null,
    ): ViewingResult<PlaybackState>

    /** POST .../playback/pause — stops playback. */
    suspend fun pause(
        sessionId: String,
        expectedRevision: Long,
        idempotencyKey: String? = null,
    ): ViewingResult<PlaybackState>

    /** POST .../playback/seek — moves playback to [positionMs]. */
    suspend fun seek(
        sessionId: String,
        expectedRevision: Long,
        positionMs: Long,
        idempotencyKey: String? = null,
    ): ViewingResult<PlaybackState>

    /**
     * Resolves the authenticated URL and headers for the session's video stream.
     * It is a separate call from the snapshot because the media bytes are
     * delivered by the media module's video route, not the viewing module, yet the
     * token handling is shared.
     */
    suspend fun videoSource(sessionId: String): ViewingResult<PlaybackSource>
}

/**
 * The outcome of a playback command when it conflicts with a newer server
 * revision. It carries the current state so the caller can resynchronise without
 * another round trip. It is raised as a [ViewingError] subtype so it flows
 * through the existing [ViewingResult] error channel.
 */
data class PlaybackConflict(val current: PlaybackState) : ViewingError
