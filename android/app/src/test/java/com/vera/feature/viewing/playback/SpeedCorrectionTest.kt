package com.vera.feature.viewing.playback

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/**
 * JVM tests for [SpeedCorrector], the pure policy that turns a synchronizer speed
 * decision into the actual speed to apply (or none).
 */
class SpeedCorrectionTest {

    private val corrector = SpeedCorrector()

    @Test
    fun `adjusts a playing player`() {
        val planned = corrector.plan(
            currentSpeed = 1.0,
            targetSpeed = 1.05,
            status = LocalPlaybackStatus.Playing,
        )
        assertEquals(1.05, planned!!, 1e-9)
    }

    @Test
    fun `does not adjust a paused player`() {
        assertNull(corrector.plan(1.0, 1.05, LocalPlaybackStatus.Paused))
    }

    @Test
    fun `does not adjust a buffering player`() {
        assertNull(corrector.plan(1.0, 1.05, LocalPlaybackStatus.Buffering))
    }

    @Test
    fun `does not adjust an ended player`() {
        assertNull(corrector.plan(1.0, 1.05, LocalPlaybackStatus.Ended))
    }

    @Test
    fun `clamps a target above the safe maximum`() {
        val planned = corrector.plan(1.0, 5.0, LocalPlaybackStatus.Playing)
        assertEquals(SyncThresholds.DEFAULT_MAX_SPEED, planned!!, 1e-9)
    }

    @Test
    fun `clamps a target below the safe minimum`() {
        val planned = corrector.plan(1.0, 0.1, LocalPlaybackStatus.Playing)
        assertEquals(SyncThresholds.DEFAULT_MIN_SPEED, planned!!, 1e-9)
    }

    @Test
    fun `drops a change too small to be worth applying`() {
        // 1.0 -> 1.001 is below the epsilon: no flicker for a noisy estimate.
        assertNull(corrector.plan(1.0, 1.001, LocalPlaybackStatus.Playing))
    }

    @Test
    fun `applies a change at the epsilon boundary or larger`() {
        val planned = corrector.plan(1.0, 1.01, LocalPlaybackStatus.Playing)
        assertEquals(1.01, planned!!, 1e-9)
    }

    @Test
    fun `returns to normal speed once caught up`() {
        val planned = corrector.plan(1.05, 1.0, LocalPlaybackStatus.Playing)
        assertEquals(1.0, planned!!, 1e-9)
    }

    @Test
    fun `a custom threshold changes the clamp band`() {
        val wide = SpeedCorrector(SyncThresholds(maxSpeed = 1.5, minSpeed = 0.5))
        assertEquals(1.5, wide.plan(1.0, 3.0, LocalPlaybackStatus.Playing)!!, 1e-9)
    }
}
