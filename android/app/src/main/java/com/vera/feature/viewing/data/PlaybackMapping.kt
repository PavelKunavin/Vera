package com.vera.feature.viewing.data

import com.vera.core.network.dto.PlaybackDto
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.domain.PlaybackStatus
import java.time.Instant

/**
 * Maps the playback wire DTO to the domain model. Timestamps fall back to
 * [Instant.EPOCH] only when the backend omitted them, which never happens for a
 * well-formed snapshot; doing so keeps a malformed response from crashing the
 * screen rather than silently trusting a bad value as "now".
 *
 * A realtime playback event carries `serverTime` but not `updatedAt` (the two are
 * the same instant there), so [updatedAt] falls back to [serverTime].
 */
internal fun PlaybackDto.toDomain(): PlaybackState {
    val server = parseInstant(serverTime)
    return PlaybackState(
        sessionId = sessionId,
        status = PlaybackStatus.fromWire(status),
        positionMs = positionMs,
        expectedPositionMs = expectedPositionMs,
        serverTime = server,
        updatedAt = if (updatedAt.isNullOrBlank()) server else parseInstant(updatedAt),
        revision = revision,
        controllerId = controllerId,
    )
}

/** Parses an RFC3339 timestamp, defaulting to the epoch when absent or malformed. */
internal fun parseInstant(value: String?): Instant =
    try {
        if (value.isNullOrBlank()) Instant.EPOCH else Instant.parse(value)
    } catch (_: Exception) {
        Instant.EPOCH
    }
