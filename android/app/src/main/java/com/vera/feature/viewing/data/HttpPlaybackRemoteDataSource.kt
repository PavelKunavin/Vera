package com.vera.feature.viewing.data

import com.google.gson.Gson
import com.google.gson.JsonObject
import com.vera.core.network.ApiException
import com.vera.core.network.HttpClient
import com.vera.core.network.bodyText
import com.vera.core.network.dto.PlaybackCommandRequestDto
import com.vera.core.network.dto.PlaybackDto
import com.vera.core.network.dto.SeekRequestDto
import com.vera.core.network.toApiException
import com.vera.feature.viewing.domain.ClockSample
import com.vera.feature.viewing.domain.PlaybackSnapshot
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.playback.MonotonicClock
import com.vera.feature.viewing.playback.SystemMonotonicClock
import java.io.IOException
import okhttp3.Request

/**
 * The remote playback operations the repository needs. It is an interface so the
 * repository's token and error-mapping logic can be unit-tested on the JVM with a
 * fake, without HTTP. The concrete implementation lives in
 * [HttpPlaybackRemoteDataSource].
 *
 * A conflict is signalled with [PlaybackRemoteConflict] rather than a generic
 * failure, because the backend returns the current state in the conflict body so
 * the client can resynchronise without another round trip.
 */
interface PlaybackRemoteDataSource {

    /**
     * GET /viewing-sessions/{sessionId}/playback.
     *
     * It returns the state together with the local timing of the exchange, so the
     * clock offset can be estimated from a *measured* round trip.
     */
    fun getPlayback(token: String, sessionId: String): PlaybackSnapshot

    /** POST /viewing-sessions/{sessionId}/playback/play. */
    fun play(token: String, sessionId: String, expectedRevision: Long, idempotencyKey: String?): PlaybackState

    /** POST /viewing-sessions/{sessionId}/playback/pause. */
    fun pause(token: String, sessionId: String, expectedRevision: Long, idempotencyKey: String?): PlaybackState

    /** POST /viewing-sessions/{sessionId}/playback/seek. */
    fun seek(
        token: String,
        sessionId: String,
        expectedRevision: Long,
        positionMs: Long,
        idempotencyKey: String?,
    ): PlaybackState
}

/**
 * Raised by the remote data source when a command's expected revision is stale.
 * It carries the server's current state so the caller can resynchronise.
 */
class PlaybackRemoteConflict(val current: PlaybackState) : Exception("playback revision conflict")

/**
 * The HTTP implementation of [PlaybackRemoteDataSource]. It reuses the shared
 * [HttpClient]; it holds no token state.
 *
 * The shared [HttpExecutor] cannot be used here because a `playback_conflict`
 * (HTTP 409) is not the uniform error envelope: it also carries a `current`
 * snapshot. This adapter therefore executes the request directly, so it can read
 * that body and raise [PlaybackRemoteConflict]; every other non-success status is
 * mapped with the same envelope logic as the executor.
 */
class HttpPlaybackRemoteDataSource(
    http: HttpClient,
    private val gson: Gson,
    /** Monotonic clock for measuring the round trip; injectable for tests. */
    private val monotonicClock: MonotonicClock = SystemMonotonicClock,
) : PlaybackRemoteDataSource {

    private val http = http

    override fun getPlayback(token: String, sessionId: String): PlaybackSnapshot {
        // The sample brackets exactly the network request: the send reading is
        // taken immediately before execute, the receive reading immediately after
        // the body has been read. This is the real boundary, so the resulting RTT
        // is a true round trip and not a simulated zero.
        val sentAt = monotonicClock.now()
        val state = run(http.newRequest(path = "/viewing-sessions/$sessionId/playback", method = "GET", bearerToken = token))
        val receivedAt = monotonicClock.now()
        return PlaybackSnapshot(
            state = state,
            clockSample = ClockSample(sentAt = sentAt, receivedAt = receivedAt, serverTime = state.serverTime),
        )
    }

    override fun play(token: String, sessionId: String, expectedRevision: Long, idempotencyKey: String?): PlaybackState =
        run(commandRequest(token, sessionId, "play", PlaybackCommandRequestDto(expectedRevision), idempotencyKey))

    override fun pause(token: String, sessionId: String, expectedRevision: Long, idempotencyKey: String?): PlaybackState =
        run(commandRequest(token, sessionId, "pause", PlaybackCommandRequestDto(expectedRevision), idempotencyKey))

    override fun seek(
        token: String,
        sessionId: String,
        expectedRevision: Long,
        positionMs: Long,
        idempotencyKey: String?,
    ): PlaybackState = run(
        commandRequest(
            token = token,
            sessionId = sessionId,
            action = "seek",
            body = SeekRequestDto(expectedRevision = expectedRevision, positionMs = positionMs),
            idempotencyKey = idempotencyKey,
        ),
    )

    private fun commandRequest(
        token: String,
        sessionId: String,
        action: String,
        body: Any,
        idempotencyKey: String?,
    ): Request {
        val headers = if (idempotencyKey != null) mapOf("Idempotency-Key" to idempotencyKey) else emptyMap()
        return http.newRequest(
            path = "/viewing-sessions/$sessionId/playback/$action",
            method = "POST",
            bearerToken = token,
            jsonBody = gson.toJson(body),
            headers = headers,
        )
    }

    private fun run(request: Request): PlaybackState {
        val response = try {
            http.execute(request)
        } catch (io: IOException) {
            throw ApiException.Network(io.message ?: "network error", io)
        }
        response.use {
            val text = it.bodyText()
            if (it.code == 409) {
                val current = conflictState(text)
                if (current != null) throw PlaybackRemoteConflict(current)
            }
            if (!it.isSuccessful) {
                throw it.toApiException(gson, text)
            }
            val dto = gson.fromJson(text, PlaybackDto::class.java)
                ?: throw ApiException.Server(null, "empty playback response")
            return dto.toDomain()
        }
    }

    /** Extracts the `current` snapshot from a conflict body, or null when absent. */
    private fun conflictState(text: String): PlaybackState? {
        val root = try {
            gson.fromJson(text, JsonObject::class.java)
        } catch (_: Exception) {
            null
        } ?: return null
        val current = root.getAsJsonObject("current") ?: return null
        val dto = try {
            gson.fromJson(current, PlaybackDto::class.java)
        } catch (_: Exception) {
            null
        } ?: return null
        return dto.toDomain()
    }
}
