package com.vera.feature.viewing.playback

import java.time.Duration
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM tests for the ported playback-synchronisation core. They mirror the
 * backend's `internal/playback` test vectors, so the Kotlin port and the Go
 * reference are proven to agree on the same inputs.
 */
class PlaybackSyncTest {

    private val synchronizer = PlaybackSynchronizer()

    private fun server(
        status: ServerPlaybackStatus,
        positionMs: Long,
        updatedAt: Instant = T0,
        revision: Long = 1,
    ) = ServerPlaybackState(status = status, positionMs = positionMs, updatedAt = updatedAt, revision = revision)

    private fun clock(offsetMs: Long = 0, rttMs: Long = 20) =
        ClockEstimate(offset = Duration.ofMillis(offsetMs), rtt = Duration.ofMillis(rttMs), valid = true)

    private fun input(
        server: ServerPlaybackState,
        local: LocalPlaybackState,
        localNow: Instant = T0,
        clock: ClockEstimate = clock(),
        supportsSpeed: Boolean = false,
    ) = SyncInput(
        server = server,
        clock = clock,
        localNow = localNow,
        local = local,
        appliedRevision = server.revision,
        supportsSpeed = supportsSpeed,
    )

    @Test
    fun `a paused server pauses a playing local player`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Paused, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Playing, 5_000),
            ),
        )
        assertEquals(PlaybackAction.Pause, decision.action)
    }

    @Test
    fun `a playing server plays a paused local player`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Playing, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Paused, 5_000),
            ),
        )
        assertEquals(PlaybackAction.Play, decision.action)
    }

    @Test
    fun `the transport is reconciled before position`() {
        // The local player is 5s ahead, but the transport disagrees: play/pause
        // wins over a seek.
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Paused, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Playing, 10_000),
            ),
        )
        assertEquals(PlaybackAction.Pause, decision.action)
    }

    @Test
    fun `a buffering local player is never forced`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Playing, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Buffering, 2_000),
            ),
        )
        assertEquals(PlaybackAction.NoOp, decision.action)
    }

    @Test
    fun `an ended local player is never forced`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Playing, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Ended, 30_000),
            ),
        )
        assertEquals(PlaybackAction.NoOp, decision.action)
    }

    @Test
    fun `small drift is a no op`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Paused, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Paused, 5_050),
            ),
        )
        assertEquals(PlaybackAction.NoOp, decision.action)
        assertEquals(5_000L, decision.expectedPositionMs)
    }

    @Test
    fun `large drift is corrected with a seek`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Paused, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Paused, 1_000),
            ),
        )
        assertEquals(PlaybackAction.Seek, decision.action)
        assertEquals(5_000L, decision.seekPositionMs)
    }

    @Test
    fun `medium drift with speed support is a speed adjustment`() {
        // The local player is 500ms behind the server: to catch up it must play
        // slightly faster (the backend's rule: drift positive means behind).
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Paused, 5_500),
                local = LocalPlaybackState(LocalPlaybackStatus.Paused, 5_000),
                supportsSpeed = true,
            ),
        )
        assertEquals(PlaybackAction.AdjustSpeed, decision.action)
        assertTrue(decision.targetSpeed > 1.0)
    }

    @Test
    fun `medium drift without speed support degrades to no op`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Paused, 5_500),
                local = LocalPlaybackState(LocalPlaybackStatus.Paused, 5_000),
                supportsSpeed = false,
            ),
        )
        assertEquals(PlaybackAction.NoOp, decision.action)
    }

    @Test
    fun `a playing server advances the expected position with elapsed server time`() {
        // The server anchor is 2s before the local now (with a zero offset), so
        // the expected position is the anchor plus 2s.
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Playing, 1_000, updatedAt = T0),
                local = LocalPlaybackState(LocalPlaybackStatus.Playing, 1_000),
                localNow = T0.plusSeconds(2),
            ),
        )
        assertEquals(3_000L, decision.expectedPositionMs)
    }

    @Test
    fun `an unknown server status is a no op`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Unknown, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Playing, 5_000),
            ),
        )
        assertEquals(PlaybackAction.NoOp, decision.action)
    }

    @Test
    fun `an adjusted player returns to normal speed once caught up`() {
        val decision = synchronizer.decide(
            input(
                server = server(ServerPlaybackStatus.Playing, 5_000),
                local = LocalPlaybackState(LocalPlaybackStatus.Playing, 5_000, speed = 1.05),
            ),
        )
        assertEquals(PlaybackAction.AdjustSpeed, decision.action)
        assertEquals(1.0, decision.targetSpeed, 1e-9)
    }

    private companion object {
        val T0: Instant = Instant.parse("2026-12-09T12:00:00Z")
    }
}
