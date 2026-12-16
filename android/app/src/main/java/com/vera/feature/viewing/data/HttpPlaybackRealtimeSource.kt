package com.vera.feature.viewing.data

import com.google.gson.Gson
import com.google.gson.JsonObject
import com.vera.core.realtime.RealtimeClient
import com.vera.core.realtime.RealtimeMessage
import com.vera.core.network.dto.PlaybackDto
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.viewing.domain.PlaybackState
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.emptyFlow
import kotlinx.coroutines.flow.mapNotNull

/**
 * The realtime implementation of [PlaybackRealtimeSource].
 *
 * It subscribes to the session's realtime channel and translates the backend's
 * `playback.started`, `playback.paused` and `playback.seeked` events into a
 * [PlaybackRealtimeSignal.Playback] carrying the server's authoritative state.
 * Connection changes surface as [PlaybackRealtimeSignal.Connected] so the
 * consumer re-fetches the snapshot on every (re)connection: the backend does not
 * replay events missed while disconnected.
 *
 * It reads the session token from the same encrypted store the auth feature
 * writes. When no token is stored (or the store is unreadable) it emits nothing;
 * the REST layer already reports the missing-session condition.
 */
class HttpPlaybackRealtimeSource(
    private val realtime: RealtimeClient,
    private val tokenStorage: AuthTokenStorage,
    private val gson: Gson,
) : PlaybackRealtimeSource {

    override fun signals(sessionId: String): Flow<PlaybackRealtimeSignal> {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            null
        } ?: return emptyFlow()

        val channel = "$SESSION_CHANNEL_PREFIX$sessionId"
        return realtime.messages(token = token, channels = listOf(channel))
            .mapNotNull { message ->
                when (message) {
                    is RealtimeMessage.Connected -> PlaybackRealtimeSignal.Connected
                    // A disconnect carries no change; the reconnection that
                    // follows emits Connected, which triggers a re-fetch.
                    is RealtimeMessage.Disconnected -> null
                    is RealtimeMessage.Event -> {
                        if (message.event.type !in PLAYBACK_EVENTS) {
                            null
                        } else {
                            parsePlayback(message.event.payload)
                                ?.let { PlaybackRealtimeSignal.Playback(it) }
                        }
                    }
                }
            }
    }

    /**
     * Parses a playback event payload into a [PlaybackState]. The event carries
     * the server state directly, so the client never has to infer the position.
     */
    private fun parsePlayback(payload: JsonObject): PlaybackState? {
        val dto = try {
            gson.fromJson(payload, PlaybackDto::class.java)
        } catch (_: Exception) {
            null
        } ?: return null
        // The event payload reuses the snapshot's wire fields; a sessionId is not
        // always present, so only require the fields the state depends on.
        return dto.toDomain()
    }

    private companion object {
        const val SESSION_CHANNEL_PREFIX = "session:"
        val PLAYBACK_EVENTS = setOf("playback.started", "playback.paused", "playback.seeked")
    }
}
