package com.vera.core.realtime

import com.google.gson.Gson
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM tests for the pure realtime wire protocol: control-frame building and
 * server-frame parsing. No socket or Android is involved.
 */
class RealtimeProtocolTest {

    private val gson = Gson()

    @Test
    fun `subscribe frame carries the type and channel`() {
        val json = RealtimeProtocol.subscribeFrame(gson, "room:abc")
        val obj = gson.fromJson(json, com.google.gson.JsonObject::class.java)

        assertEquals("subscribe", obj.get("type").asString)
        assertEquals("room:abc", obj.get("channel").asString)
    }

    @Test
    fun `unsubscribe frame carries the type and channel`() {
        val json = RealtimeProtocol.unsubscribeFrame(gson, "session:xyz")
        val obj = gson.fromJson(json, com.google.gson.JsonObject::class.java)

        assertEquals("unsubscribe", obj.get("type").asString)
        assertEquals("session:xyz", obj.get("channel").asString)
    }

    @Test
    fun `connected frame is parsed`() {
        val frame = RealtimeProtocol.parseServerFrame(gson, """{"type":"connected","connectionId":"c1"}""")

        assertEquals(ServerFrame.Connected, frame)
    }

    @Test
    fun `ack frame is parsed with its action and channel`() {
        val frame = RealtimeProtocol.parseServerFrame(
            gson,
            """{"type":"ack","action":"subscribe","channel":"room:abc"}""",
        )

        assertEquals(ServerFrame.Ack(action = "subscribe", channel = "room:abc"), frame)
    }

    @Test
    fun `event frame is parsed into a typed event with an opaque payload`() {
        val frame = RealtimeProtocol.parseServerFrame(
            gson,
            """{"type":"event","event":{"id":"e1","type":"content_selected","channel":"room:abc",""" +
                """"createdAt":"2026-01-01T00:00:00Z","payload":{"selectionVersion":3,"selectedContentId":"c9"}}}""",
        )

        assertTrue(frame is ServerFrame.Event)
        val event = (frame as ServerFrame.Event).event
        assertEquals("e1", event.id)
        assertEquals("content_selected", event.type)
        assertEquals("room:abc", event.channel)
        assertEquals(3L, event.payload.get("selectionVersion").asLong)
        assertEquals("c9", event.payload.get("selectedContentId").asString)
    }

    @Test
    fun `error frame is parsed`() {
        val frame = RealtimeProtocol.parseServerFrame(
            gson,
            """{"type":"error","error":{"code":"not_found","message":"nope"}}""",
        )

        assertEquals(ServerFrame.Error(code = "not_found", message = "nope"), frame)
    }

    @Test
    fun `an unknown frame type is ignored rather than fatal`() {
        assertNull(RealtimeProtocol.parseServerFrame(gson, """{"type":"mystery"}"""))
    }

    @Test
    fun `malformed json is ignored rather than fatal`() {
        assertNull(RealtimeProtocol.parseServerFrame(gson, "not json at all"))
    }
}
