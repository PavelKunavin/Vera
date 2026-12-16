package com.vera.feature.viewing.playback

import java.time.Instant

/**
 * The pure playback-synchronisation core, ported from the backend's
 * `internal/playback` reference implementation.
 *
 * It is deliberately free of Android, Media3 and any I/O: it takes an estimated
 * server time, the server-authoritative snapshot and the local player's own
 * state, and returns a single decision. Keeping it pure makes it unit-testable
 * on the JVM with controlled clocks and vectors shared with the backend, and it
 * keeps the "server is the source of truth" rule in one auditable place.
 */

/** The correction the synchronizer asks the media player to apply. */
enum class PlaybackAction {
    /** The player is close enough, or no safe correction is available. */
    NoOp,

    /** The local player should be playing but is paused. */
    Play,

    /** The local player should be paused but is playing. */
    Pause,

    /** The local player should jump to [SyncDecision.seekPositionMs]. */
    Seek,

    /** The local player should change its speed to [SyncDecision.targetSpeed]. */
    AdjustSpeed,
}

/** The playback status the server holds for a session. */
enum class ServerPlaybackStatus(val wire: String) {
    Playing("playing"),
    Paused("paused"),
    Unknown("");

    companion object {
        fun fromWire(value: String?): ServerPlaybackStatus =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/** The media player's own status. */
sealed interface LocalPlaybackStatus {
    data object Playing : LocalPlaybackStatus
    data object Paused : LocalPlaybackStatus

    /** The player cannot currently advance (it is filling its buffer). */
    data object Buffering : LocalPlaybackStatus

    /** The player has reached the end of the content. */
    data object Ended : LocalPlaybackStatus
}

/** The server-authoritative playback state as seen by a client. */
data class ServerPlaybackState(
    val status: ServerPlaybackStatus,
    /** The anchor position: position at [updatedAt] when playing, frozen when paused. */
    val positionMs: Long,
    /** The server-time anchor for [positionMs]. It is a server timestamp. */
    val updatedAt: Instant,
    /** The server state version. */
    val revision: Long,
)

/** The media player's own state. */
data class LocalPlaybackState(
    val status: LocalPlaybackStatus,
    val positionMs: Long,
    /** The player's current speed; 1.0 is normal. */
    val speed: Double = 1.0,
)

/**
 * The estimated relation between the local monotonic clock and the server clock,
 * derived from a request/response exchange. Only the offset is estimated; the
 * device wall clock is never treated as absolute truth.
 */
data class ClockEstimate(
    /** Server time minus local time at the sample instant. */
    val offset: java.time.Duration,
    /** The round-trip time of the exchange the estimate came from. */
    val rtt: java.time.Duration,
    /** Whether an estimate has been made; a default instance is not valid. */
    val valid: Boolean,
) {
    /** Estimates the server time at the given local instant. */
    fun serverTime(localNow: Instant): Instant = localNow.plus(offset)

    companion object {
        val INVALID = ClockEstimate(java.time.Duration.ZERO, java.time.Duration.ZERO, valid = false)
    }
}

/** The complete input to one synchronization decision. */
data class SyncInput(
    val server: ServerPlaybackState,
    val clock: ClockEstimate,
    /** The current local time from a monotonic source. */
    val localNow: Instant,
    val local: LocalPlaybackState,
    /** The server revision the client has already applied. */
    val appliedRevision: Long,
    /** Whether the player can adjust playback speed. */
    val supportsSpeed: Boolean,
)

/** The synchronizer's answer for one decision. */
data class SyncDecision(
    val action: PlaybackAction,
    /** Valid when [action] is [PlaybackAction.Seek]; always non-negative. */
    val seekPositionMs: Long = 0,
    /** Valid when [action] is [PlaybackAction.AdjustSpeed]. */
    val targetSpeed: Double = 1.0,
    /** The position the server state implies at the estimated server time. */
    val expectedPositionMs: Long = 0,
    /** [expectedPositionMs] minus the local position; positive means behind. */
    val driftMs: Long = 0,
    /** A short, stable explanation of the decision. */
    val reason: String = "",
)

/**
 * The numeric tolerances the algorithm uses, centralized so no magic number is
 * scattered. Zero values fall back to the documented defaults.
 */
data class SyncThresholds(
    val smallDriftMs: Long = DEFAULT_SMALL_DRIFT_MS,
    val mediumDriftMs: Long = DEFAULT_MEDIUM_DRIFT_MS,
    val speedCorrectionFactor: Double = DEFAULT_SPEED_CORRECTION_FACTOR,
    val maxSpeed: Double = DEFAULT_MAX_SPEED,
    val minSpeed: Double = DEFAULT_MIN_SPEED,
    val maxTrustedRttMs: Long = DEFAULT_MAX_TRUSTED_RTT_MS,
) {
    fun normalized(): SyncThresholds {
        val small = if (smallDriftMs > 0) smallDriftMs else DEFAULT_SMALL_DRIFT_MS
        var medium = if (mediumDriftMs > 0) mediumDriftMs else DEFAULT_MEDIUM_DRIFT_MS
        if (medium < small) medium = small
        return copy(
            smallDriftMs = small,
            mediumDriftMs = medium,
            speedCorrectionFactor = if (speedCorrectionFactor > 0) {
                speedCorrectionFactor
            } else {
                DEFAULT_SPEED_CORRECTION_FACTOR
            },
            maxSpeed = if (maxSpeed > 1.0) maxSpeed else DEFAULT_MAX_SPEED,
            minSpeed = if (minSpeed > 0.0 && minSpeed < 1.0) minSpeed else DEFAULT_MIN_SPEED,
            maxTrustedRttMs = if (maxTrustedRttMs > 0) maxTrustedRttMs else DEFAULT_MAX_TRUSTED_RTT_MS,
        )
    }

    companion object {
        const val DEFAULT_SMALL_DRIFT_MS = 150L
        const val DEFAULT_MEDIUM_DRIFT_MS = 1000L
        const val DEFAULT_SPEED_CORRECTION_FACTOR = 0.05
        const val DEFAULT_MAX_SPEED = 1.1
        const val DEFAULT_MIN_SPEED = 0.9
        const val DEFAULT_MAX_TRUSTED_RTT_MS = 2000L
    }
}

/**
 * The pure synchronization core. It holds only the centralized thresholds and is
 * stateless otherwise, so one instance may be reused for every decision.
 */
class PlaybackSynchronizer(
    thresholds: SyncThresholds = SyncThresholds(),
) {
    val thresholds: SyncThresholds = thresholds.normalized()

    /**
     * Computes the correction the player should apply. It is a pure function of
     * [input]:
     *
     *  1. Compute the position the server implies at the estimated server time.
     *  2. Reconcile the transport (play/pause) first.
     *  3. With the transport in agreement, correct position drift within one of
     *     three zones: no op (small), speed (medium, when supported), seek
     *     (large).
     */
    fun decide(input: SyncInput): SyncDecision {
        val expected = expectedPosition(input)
        val drift = expected - input.local.positionMs

        // A stalled or ended local player is never forced.
        val status = input.local.status
        if (status is LocalPlaybackStatus.Buffering || status is LocalPlaybackStatus.Ended) {
            return SyncDecision(
                action = PlaybackAction.NoOp,
                expectedPositionMs = expected,
                driftMs = drift,
                reason = "local player cannot act (stalled or ended)",
            )
        }

        // Transport reconciliation.
        when (input.server.status) {
            ServerPlaybackStatus.Playing -> {
                if (status !is LocalPlaybackStatus.Playing) {
                    return SyncDecision(
                        action = PlaybackAction.Play,
                        expectedPositionMs = expected,
                        driftMs = drift,
                        reason = "server is playing but the local player is not",
                    )
                }
            }

            ServerPlaybackStatus.Paused -> {
                if (status is LocalPlaybackStatus.Playing) {
                    return SyncDecision(
                        action = PlaybackAction.Pause,
                        expectedPositionMs = expected,
                        driftMs = drift,
                        reason = "server is paused but the local player is playing",
                    )
                }
            }

            ServerPlaybackStatus.Unknown -> {
                return SyncDecision(
                    action = PlaybackAction.NoOp,
                    expectedPositionMs = expected,
                    driftMs = drift,
                    reason = "unknown server status",
                )
            }
        }

        val absDrift = if (drift < 0) -drift else drift

        // Return an already speed-adjusted player to normal once it has caught up.
        if (status is LocalPlaybackStatus.Playing && input.local.speed != 1.0 && input.local.speed != 0.0) {
            if (absDrift <= thresholds.smallDriftMs) {
                return SyncDecision(
                    action = PlaybackAction.AdjustSpeed,
                    targetSpeed = 1.0,
                    expectedPositionMs = expected,
                    driftMs = drift,
                    reason = "return to normal speed after catching up",
                )
            }
        }

        return when {
            absDrift <= thresholds.smallDriftMs -> SyncDecision(
                action = PlaybackAction.NoOp,
                expectedPositionMs = expected,
                driftMs = drift,
                reason = "within the small-drift tolerance",
            )

            absDrift <= thresholds.mediumDriftMs -> {
                if (!input.supportsSpeed || !input.clock.valid || input.clock.rtt.toMillis() > thresholds.maxTrustedRttMs) {
                    SyncDecision(
                        action = PlaybackAction.NoOp,
                        expectedPositionMs = expected,
                        driftMs = drift,
                        reason = "medium drift but no safe soft correction available",
                    )
                } else {
                    val base = 1.0 + thresholds.speedCorrectionFactor
                    val target = clampSpeed(
                        if (drift < 0) 1.0 - thresholds.speedCorrectionFactor else base,
                        thresholds.minSpeed,
                        thresholds.maxSpeed,
                    )
                    SyncDecision(
                        action = PlaybackAction.AdjustSpeed,
                        targetSpeed = target,
                        expectedPositionMs = expected,
                        driftMs = drift,
                        reason = "medium drift corrected with a speed adjustment",
                    )
                }
            }

            else -> SyncDecision(
                action = PlaybackAction.Seek,
                seekPositionMs = expected,
                expectedPositionMs = expected,
                driftMs = drift,
                reason = "large drift corrected with a seek",
            )
        }
    }

    /** The server-implied position at the estimated server time, never negative. */
    private fun expectedPosition(input: SyncInput): Long {
        var position = input.server.positionMs
        if (input.server.status == ServerPlaybackStatus.Playing) {
            val serverNow = input.clock.serverTime(input.localNow)
            val elapsed = java.time.Duration.between(input.server.updatedAt, serverNow).toMillis()
            if (elapsed > 0) position += elapsed
        }
        return if (position < 0) 0 else position
    }

    /** Bounds a speed to [min, max]. */
    private fun clampSpeed(speed: Double, min: Double, max: Double): Double = when {
        speed < min -> min
        speed > max -> max
        else -> speed
    }
}
