package com.vera.feature.viewing.playback

import java.time.Duration
import java.time.Instant

/**
 * Estimates the local/server clock offset from request/response exchanges, ported
 * from the backend's `ClockEstimator`.
 *
 * It makes the standard NTP-style assumption that each leg of an exchange takes
 * half the measured round trip, so the server time at the midpoint of the
 * exchange is the reported server time. The sample with the smallest round trip
 * is kept, because a low-RTT exchange bounds the offset far more tightly than a
 * noisy one. This is enough to keep a group's playback within the algorithm's
 * tolerances; it is not a full NTP implementation.
 *
 * The instants it is given must come from a monotonic source (see
 * [MonotonicClock]), not from the device wall clock: only the *difference*
 * between the send and receive readings is meaningful, and a wall-clock step
 * (an NTP correction, a manual change) must not be mistaken for network latency.
 *
 * A sample whose round trip exceeds [maxSampleRtt] is rejected outright rather
 * than merely deprioritised: a very slow exchange is a poor bound, and a client
 * that only ever sees such exchanges is better told "the server clock is
 * unknown" than handed a wrong offset. Then the synchronizer safely degrades
 * (no soft correction) instead of applying a bad one.
 *
 * Not safe for concurrent use: one belongs to one connection or measurement loop.
 */
class ClockEstimator(
    /** Largest round trip a sample may have to be trusted. */
    private val maxSampleRtt: Duration = Duration.ofMillis(DEFAULT_MAX_SAMPLE_RTT_MS),
) {

    private var best: ClockEstimate = ClockEstimate.INVALID
    private var haveBest = false

    /**
     * Records one completed exchange and returns the resulting estimate.
     * [sentAt]/[receivedAt] are local monotonic instants and [serverTime] is the
     * server time the response carried (for example a snapshot's `serverTime`).
     *
     * An exchange slower than [maxSampleRtt] is not used: it neither becomes nor
     * replaces the estimate, so it cannot poison it.
     */
    fun sample(sentAt: Instant, receivedAt: Instant, serverTime: Instant): ClockEstimate {
        var rtt = Duration.between(sentAt, receivedAt)
        if (rtt.isNegative) rtt = Duration.ZERO

        // Reject an unreliable sample rather than letting it set or worsen the
        // estimate. Keeping the current best (or "none yet") is the safe choice:
        // the synchronizer will not use an invalid estimate for a soft
        // correction.
        if (rtt > maxSampleRtt) {
            return best
        }

        // Assume the response was produced at the midpoint of the exchange.
        val midpoint = sentAt.plus(rtt.dividedBy(2))
        val estimate = ClockEstimate(
            offset = Duration.between(midpoint, serverTime),
            rtt = rtt,
            valid = true,
        )

        // Keep the tightest bound seen. A first (trusted) sample is always kept;
        // a later one replaces it only when it is at least as tight.
        if (!haveBest || estimate.rtt <= best.rtt) {
            best = estimate
            haveBest = true
        }
        return best
    }

    /** Returns the best estimate so far, or [ClockEstimate.INVALID] when none. */
    fun estimate(): ClockEstimate = best

    /** Discards the current estimate, for example after a long disconnect. */
    fun reset() {
        best = ClockEstimate.INVALID
        haveBest = false
    }

    companion object {
        /**
         * Largest usable sample round trip. It mirrors the synchronizer's
         * [SyncThresholds.DEFAULT_MAX_TRUSTED_RTT_MS]: a round trip past it is too
         * uncertain to bound the offset usefully.
         */
        const val DEFAULT_MAX_SAMPLE_RTT_MS: Long = 2_000L
    }
}
