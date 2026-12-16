package com.vera.feature.viewing.data

import com.vera.feature.viewing.domain.ClockSample
import com.vera.feature.viewing.domain.PlaybackSnapshot
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.domain.PlaybackStatus
import java.time.Duration
import java.time.Instant

/**
 * A scripted, in-memory [PlaybackRemoteDataSource] for repository tests. It
 * records the token, session, revision and position it was called with and can
 * fail per operation, or raise a conflict.
 *
 * [getPlayback] returns a [PlaybackSnapshot] whose monotonic timestamps come from
 * the scripted [sample] clock, so a test can assert the round trip the repository
 * measured without any real time passing.
 */
class FakePlaybackRemoteDataSource(
    var state: PlaybackState = SAMPLE_PLAYING,
    var error: Throwable? = null,
    var conflict: PlaybackState? = null,
    /** The sample returned by [getPlayback]; defaults to a 20ms round trip. */
    var sample: ClockSample = DEFAULT_SAMPLE,
) : PlaybackRemoteDataSource {

    var lastToken: String? = null
        private set
    var lastSessionId: String? = null
        private set
    var lastExpectedRevision: Long? = null
        private set
    var lastPositionMs: Long? = null
        private set
    var lastIdempotencyKey: String? = null
        private set
    var getCalls = 0
        private set
    var playCalls = 0
        private set
    var pauseCalls = 0
        private set
    var seekCalls = 0
        private set

    override fun getPlayback(token: String, sessionId: String): PlaybackSnapshot {
        lastToken = token
        lastSessionId = sessionId
        getCalls++
        error?.let { throw it }
        return PlaybackSnapshot(state = state, clockSample = sample)
    }

    override fun play(token: String, sessionId: String, expectedRevision: Long, idempotencyKey: String?): PlaybackState {
        lastToken = token
        lastSessionId = sessionId
        lastExpectedRevision = expectedRevision
        lastIdempotencyKey = idempotencyKey
        playCalls++
        conflict?.let { throw PlaybackRemoteConflict(it) }
        error?.let { throw it }
        return state
    }

    override fun pause(token: String, sessionId: String, expectedRevision: Long, idempotencyKey: String?): PlaybackState {
        lastToken = token
        lastSessionId = sessionId
        lastExpectedRevision = expectedRevision
        lastIdempotencyKey = idempotencyKey
        pauseCalls++
        conflict?.let { throw PlaybackRemoteConflict(it) }
        error?.let { throw it }
        return state
    }

    override fun seek(
        token: String,
        sessionId: String,
        expectedRevision: Long,
        positionMs: Long,
        idempotencyKey: String?,
    ): PlaybackState {
        lastToken = token
        lastSessionId = sessionId
        lastExpectedRevision = expectedRevision
        lastPositionMs = positionMs
        lastIdempotencyKey = idempotencyKey
        seekCalls++
        conflict?.let { throw PlaybackRemoteConflict(it) }
        error?.let { throw it }
        return state
    }

    companion object {
        const val SESSION_ID = "55555555-5555-5555-5555-555555555555"
        const val CONTROLLER_ID = "11111111-1111-1111-1111-111111111111"
        val T0: Instant = Instant.parse("2026-01-01T00:00:00Z")

        val SAMPLE_PLAYING = PlaybackState(
            sessionId = SESSION_ID,
            status = PlaybackStatus.Playing,
            positionMs = 1_000,
            expectedPositionMs = 1_000,
            serverTime = T0,
            updatedAt = T0,
            revision = 3,
            controllerId = CONTROLLER_ID,
        )

        /** A 20ms round trip whose midpoint is exactly [T0]. */
        val DEFAULT_SAMPLE = ClockSample(
            sentAt = T0.minus(Duration.ofMillis(10)),
            receivedAt = T0.plus(Duration.ofMillis(10)),
            serverTime = T0,
        )
    }
}
