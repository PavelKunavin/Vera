package com.vera.feature.cinemaroom.data

import com.google.gson.JsonObject
import com.vera.core.realtime.RealtimeClient
import com.vera.core.realtime.RealtimeMessage
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import com.vera.feature.cinemaroom.domain.RoomSelectionUpdate
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.emptyFlow
import kotlinx.coroutines.flow.mapNotNull

/**
 * The realtime implementation of [RoomRealtimeSource].
 *
 * It subscribes to the room's realtime channel and translates the backend
 * `content_selected` event into a [RoomSelectionUpdate], surfacing connection
 * changes as [RoomRealtimeSignal.Connected] so the consumer re-fetches the room's
 * current state on every (re)connection.
 *
 * It reads the session token from the same encrypted store the auth feature
 * writes. When no token is stored (or the store is unreadable) it emits nothing:
 * a missing session means no realtime channel, and the REST layer already reports
 * the condition.
 */
class HttpRoomRealtimeSource(
    private val realtime: RealtimeClient,
    private val tokenStorage: AuthTokenStorage,
) : RoomRealtimeSource {

    override fun signals(roomId: String): Flow<RoomRealtimeSignal> {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            null
        } ?: return emptyFlow()

        val channel = "$ROOM_CHANNEL_PREFIX$roomId"
        return realtime.messages(token = token, channels = listOf(channel))
            .mapNotNull { message ->
                when (message) {
                    is RealtimeMessage.Connected -> RoomRealtimeSignal.Connected
                    // A disconnect carries no selection change; the reconnection
                    // that follows emits Connected, which triggers a re-fetch.
                    is RealtimeMessage.Disconnected -> null
                    is RealtimeMessage.Event ->
                        if (message.event.type != CONTENT_SELECTED) {
                            null
                        } else {
                            parseSelection(message.event.payload)?.let { RoomRealtimeSignal.Selection(it) }
                        }
                }
            }
    }

    /** Parses a `content_selected` payload, or null when it is not one. */
    private fun parseSelection(payload: JsonObject): RoomSelectionUpdate? {
        val version = payload.get("selectionVersion")?.asLong ?: return null
        val contentId = payload.get("selectedContentId")
            ?.takeUnless { it.isJsonNull }
            ?.asString
        val selectedAt = payload.get("selectedAt")
            ?.takeUnless { it.isJsonNull }
            ?.asString
        return RoomSelectionUpdate(contentId = contentId, version = version, selectedAt = selectedAt)
    }

    private companion object {
        const val ROOM_CHANNEL_PREFIX = "room:"
        const val CONTENT_SELECTED = "content_selected"
    }
}
