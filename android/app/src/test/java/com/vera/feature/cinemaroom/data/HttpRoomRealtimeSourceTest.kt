package com.vera.feature.cinemaroom.data

import com.google.gson.Gson
import com.google.gson.JsonObject
import com.vera.core.realtime.RealtimeClient
import com.vera.core.realtime.RealtimeMessage
import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A scripted [RealtimeClient] that replays queued messages on collection. */
private class FakeRealtimeClient(
    private val messages: List<RealtimeMessage> = emptyList(),
) : RealtimeClient {
    var lastToken: String? = null
        private set
    var lastChannels: List<String> = emptyList()
        private set

    override fun messages(token: String, channels: List<String>): Flow<RealtimeMessage> = flow {
        lastToken = token
        lastChannels = channels
        for (message in messages) emit(message)
    }
}

/** A [RealtimeClient] whose stream never completes, so signals can be pushed live. */
private class LiveRealtimeClient : RealtimeClient {
    val flow = MutableSharedFlow<RealtimeMessage>(extraBufferCapacity = 16)

    override fun messages(token: String, channels: List<String>): Flow<RealtimeMessage> = flow
}

/**
 * JVM tests for [HttpRoomRealtimeSource]: it subscribes to the room channel,
 * translates `content_selected` events into selection updates, surfaces
 * connections, and ignores unrelated events.
 */
class HttpRoomRealtimeSourceTest {

    private val gson = Gson()

    private fun event(type: String, payload: JsonObject): RealtimeMessage =
        RealtimeMessage.Event(
            com.vera.core.realtime.RealtimeEvent(
                id = "e-${payload.hashCode()}",
                type = type,
                channel = "room:r1",
                payload = payload,
            ),
        )

    @Test
    fun `no session yields an empty stream`() = runTest {
        val client = FakeRealtimeClient()
        val source = HttpRoomRealtimeSource(client, FakeTokenStorageForRooms(null))

        val signals = source.signals("r1").toList()

        assertTrue(signals.isEmpty())
        assertNull(client.lastToken)
    }

    @Test
    fun `it subscribes to the room channel with the stored token`() = runTest {
        val client = FakeRealtimeClient(
            messages = listOf(RealtimeMessage.Connected),
        )
        val source = HttpRoomRealtimeSource(client, FakeTokenStorageForRooms("tok"))

        source.signals("room-123").toList()

        assertEquals("tok", client.lastToken)
        assertEquals(listOf("room:room-123"), client.lastChannels)
    }

    @Test
    fun `a content_selected event becomes a selection signal`() = runTest {
        val payload = JsonObject().apply {
            addProperty("selectionVersion", 4)
            addProperty("selectedContentId", "content-9")
            addProperty("selectedAt", "2026-01-01T00:00:00Z")
        }
        val client = FakeRealtimeClient(
            messages = listOf(RealtimeMessage.Connected, event("content_selected", payload)),
        )
        val source = HttpRoomRealtimeSource(client, FakeTokenStorageForRooms("tok"))

        val signals = source.signals("r1").toList()

        assertEquals(2, signals.size)
        assertEquals(RoomRealtimeSignal.Connected, signals[0])
        val selection = signals[1] as RoomRealtimeSignal.Selection
        assertEquals("content-9", selection.update.contentId)
        assertEquals(4L, selection.update.version)
    }

    @Test
    fun `a clearing event carries a null content id`() = runTest {
        val payload = JsonObject().apply {
            addProperty("selectionVersion", 6)
            add("selectedContentId", com.google.gson.JsonNull.INSTANCE)
        }
        val client = FakeRealtimeClient(messages = listOf(event("content_selected", payload)))
        val source = HttpRoomRealtimeSource(client, FakeTokenStorageForRooms("tok"))

        val signals = source.signals("r1").toList()

        val selection = signals.single() as RoomRealtimeSignal.Selection
        assertNull(selection.update.contentId)
        assertEquals(6L, selection.update.version)
    }

    @Test
    fun `an unrelated event is ignored`() = runTest {
        val client = FakeRealtimeClient(messages = listOf(event("something_else", JsonObject())))
        val source = HttpRoomRealtimeSource(client, FakeTokenStorageForRooms("tok"))

        val signals = source.signals("r1").toList()

        assertTrue(signals.isEmpty())
    }

    @Test
    fun `a disconnect is not surfaced as a signal`() = runTest {
        val client = FakeRealtimeClient(
            messages = listOf(RealtimeMessage.Connected, RealtimeMessage.Disconnected, RealtimeMessage.Connected),
        )
        val source = HttpRoomRealtimeSource(client, FakeTokenStorageForRooms("tok"))

        val signals = source.signals("r1").toList()

        assertEquals(2, signals.size)
        assertTrue(signals.all { it == RoomRealtimeSignal.Connected })
    }
}
