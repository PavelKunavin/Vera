package com.vera.feature.viewing.playback

import kotlin.math.abs

/**
 * Decides whether — and to what value — a synchronizer speed decision should be
 * applied to the media player.
 *
 * Applying a speed is a small piece of policy that must be unit-testable without
 * Android or Media3, and it must agree with the synchronizer's own bounds, so it
 * lives here as a pure function sharing [SyncThresholds]. [ViewingPlayer] only
 * performs the resulting `setPlaybackParameters` call.
 *
 * Three rules keep the correction safe and non-flickering:
 *
 *  - only a genuinely *playing* player is adjusted: a speed has no meaning while
 *    buffering, paused or ended, and changing it there would be ignored or cause
 *    a jump when playback resumes;
 *  - the target is clamped to the synchronizer's `[minSpeed, maxSpeed]` band, so a
 *    bad or out-of-range value can never be written;
 *  - a change smaller than [DEFAULT_EPSILON] is dropped, so an unstable clock
 *    estimate cannot make the speed oscillate between two neighbouring values.
 */
class SpeedCorrector(
    thresholds: SyncThresholds = SyncThresholds(),
) {
    private val thresholds: SyncThresholds = thresholds.normalized()

    /**
     * Returns the speed to set, or null when no change should be made.
     *
     * @param currentSpeed the player's current speed.
     * @param targetSpeed the synchronizer's requested speed.
     * @param status the player's current transport status.
     */
    fun plan(currentSpeed: Double, targetSpeed: Double, status: LocalPlaybackStatus): Double? {
        // A speed is only meaningful on a playing player.
        if (status !is LocalPlaybackStatus.Playing) return null

        val clamped = targetSpeed.coerceIn(thresholds.minSpeed, thresholds.maxSpeed)
        if (abs(currentSpeed - clamped) < DEFAULT_EPSILON) return null
        return clamped
    }

    companion object {
        /** Smallest speed change worth applying, to avoid flicker. */
        const val DEFAULT_EPSILON = 0.005
    }
}
