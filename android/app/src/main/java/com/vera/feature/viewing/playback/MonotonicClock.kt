package com.vera.feature.viewing.playback

import java.time.Instant

/**
 * A monotonic time source for measuring intervals.
 *
 * Unlike [Instant.now], a [MonotonicClock] never jumps when the device wall clock
 * is adjusted (a manual change, an NTP correction or a timezone update). That is
 * exactly what a round-trip measurement needs: only the *difference* between two
 * readings is meaningful, and it must not be perturbed by a wall-clock step.
 *
 * Readings are represented as [Instant]s anchored near the epoch. Their absolute
 * value is meaningless; [ClockEstimator] keeps only the difference between two
 * readings and the offset to the server clock, and the synchronizer queries the
 * same clock later, so the arbitrary origin cancels out. This is the same
 * property Go's `time.Time` monotonic readings rely on in the backend reference.
 */
fun interface MonotonicClock {
    /** The current reading; monotonically non-decreasing. */
    fun now(): Instant
}

/**
 * The production [MonotonicClock], backed by [System.nanoTime].
 *
 * [System.nanoTime] is the JVM's monotonic source: it is unaffected by wall
 * clock changes and is suitable only for measuring elapsed time. Its origin is
 * unspecified but process-wide, so every instance observes the same base and
 * their readings are directly comparable.
 */
object SystemMonotonicClock : MonotonicClock {
    override fun now(): Instant = Instant.EPOCH.plusNanos(System.nanoTime())
}
