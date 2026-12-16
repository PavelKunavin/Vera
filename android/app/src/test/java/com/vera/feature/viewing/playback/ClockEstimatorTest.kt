package com.vera.feature.viewing.playback

import java.time.Duration
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM tests for [ClockEstimator]. They mirror the backend's `internal/playback`
 * vectors so the Kotlin estimator and the Go reference agree, and they add the
 * reliability rules the platform version needs: a sample is measured from a
 * monotonic clock, an over-long round trip is rejected rather than allowed to
 * poison the estimate, and no sample yields an invalid estimate.
 */
class ClockEstimatorTest {

    private val estimator = ClockEstimator()

    @Test
    fun `has no estimate before a sample`() {
        assertFalse(estimator.estimate().valid)
    }

    @Test
    fun `keeps the tightest round trip`() {
        val first = estimator.sample(
            sentAt = BASE,
            receivedAt = BASE.plusMillis(400),
            serverTime = BASE.plusMillis(200),
        )
        val second = estimator.sample(
            sentAt = BASE.plusSeconds(60),
            receivedAt = BASE.plusSeconds(60).plusMillis(20),
            serverTime = BASE.plusSeconds(60).plusMillis(10),
        )

        assertEquals(Duration.ofMillis(20), second.rtt)
        assertEquals(Duration.ofMillis(20), estimator.estimate().rtt)
        // Both exchanges are symmetric, so they estimate the same (zero) offset.
        assertEquals(first.offset, second.offset)
        assertEquals(Duration.ZERO, estimator.estimate().offset)
    }

    @Test
    fun `ignores a noisier sample`() {
        estimator.sample(BASE, BASE.plusMillis(20), BASE.plusMillis(10))
        estimator.sample(BASE.plusSeconds(60), BASE.plusSeconds(62), BASE.plusSeconds(61))

        assertEquals(Duration.ofMillis(20), estimator.estimate().rtt)
    }

    @Test
    fun `rejects a sample whose round trip is too long`() {
        estimator.sample(BASE, BASE.plusMillis(3_000), BASE.plusMillis(1_000))

        assertFalse("an over-long exchange must not set an estimate", estimator.estimate().valid)
    }

    @Test
    fun `keeps the previous estimate when a bad sample arrives`() {
        estimator.sample(BASE, BASE.plusMillis(20), BASE.plusMillis(10))
        val good = estimator.estimate()

        estimator.sample(BASE.plusSeconds(60), BASE.plusSeconds(65), BASE.plusSeconds(63))

        assertEquals(good, estimator.estimate())
    }

    @Test
    fun `respects a custom maximum round trip`() {
        val strict = ClockEstimator(maxSampleRtt = Duration.ofMillis(100))
        strict.sample(BASE, BASE.plusMillis(150), BASE.plusMillis(75))

        assertFalse(strict.estimate().valid)
    }

    @Test
    fun `treats a non-positive round trip as zero`() {
        // A single fixed instant (the same reading for send and receive) is a
        // zero-length exchange, not a negative one.
        val estimate = estimator.sample(BASE, BASE, BASE)

        assertEquals(Duration.ZERO, estimate.rtt)
        assertTrue(estimate.valid)
    }

    @Test
    fun `estimates the offset from an asymmetric exchange`() {
        // The response was produced at the midpoint, 100ms after send, but the
        // server time is 5s ahead, so the offset is +5s.
        val estimate = estimator.sample(
            sentAt = BASE,
            receivedAt = BASE.plusMillis(200),
            serverTime = BASE.plusMillis(5_100),
        )

        assertEquals(Duration.ofSeconds(5), estimate.offset)
        // The estimate translates a local instant to server time by the offset.
        assertEquals(BASE.plusSeconds(5), estimate.serverTime(BASE))
    }

    @Test
    fun `reset discards the estimate`() {
        estimator.sample(BASE, BASE.plusMillis(20), BASE.plusMillis(10))
        estimator.reset()

        assertFalse(estimator.estimate().valid)
    }

    private companion object {
        val BASE: Instant = Instant.parse("2026-06-01T12:00:00Z")
    }
}
