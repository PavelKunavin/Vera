package com.vera.feature.viewing.domain

import java.time.Instant

/**
 * The local timing and server anchor of one playback-snapshot exchange, captured
 * at the transport boundary.
 *
 * [sentAt] and [receivedAt] are readings from a monotonic clock (they are
 * meaningful only as a difference, never as wall-clock instants), taken
 * immediately before the request was sent and immediately after its body was
 * read. Their difference is the real round-trip time of the exchange, which
 * [serverTime] is paired with. Together they let the caller estimate the
 * local/server clock offset from a real RTT, instead of the artificial zero RTT a
 * simulated sample gives.
 *
 * The sample is produced where the HTTP request is actually performed, not in
 * the UI, because only there can the elapsed time be measured truthfully.
 */
data class ClockSample(
    /** Monotonic reading taken just before the request was sent. */
    val sentAt: Instant,
    /** Monotonic reading taken just after the response body was received. */
    val receivedAt: Instant,
    /** The server time the response carried (its `serverTime`). */
    val serverTime: Instant,
)

/**
 * One authoritative playback snapshot together with the timing of the exchange
 * that fetched it.
 *
 * [clockSample] is optional: a state that reached the client by any path other
 * than a measured REST fetch (for example a realtime event, or a command
 * response) has none, and then the client keeps the estimate it already has.
 */
data class PlaybackSnapshot(
    val state: PlaybackState,
    val clockSample: ClockSample?,
)
