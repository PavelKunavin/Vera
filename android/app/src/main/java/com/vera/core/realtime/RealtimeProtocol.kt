package com.vera.core.realtime

import com.google.gson.Gson
import com.google.gson.JsonObject
import com.google.gson.annotations.SerializedName

/**
 * The realtime wire protocol, kept pure so it can be unit-tested on the JVM
 * without a socket.
 *
 * Inbound control frames are small JSON objects with a `type` and a `channel`
 * (plus an optional `requestId` echoed in the ack). Outbound frames are
 * `connected`, `ack`, `event` and `error`. An `event` frame wraps the delivered
 * event, whose `payload` is opaque to this transport and interpreted by the
 * consumer.
 */
internal object RealtimeProtocol {

    /** Builds a subscribe control frame for [channel]. */
    fun subscribeFrame(gson: Gson, channel: String): String {
        val obj = JsonObject()
        obj.addProperty("type", "subscribe")
        obj.addProperty("channel", channel)
        return gson.toJson(obj)
    }

    /** Builds an unsubscribe control frame for [channel]. */
    fun unsubscribeFrame(gson: Gson, channel: String): String {
        val obj = JsonObject()
        obj.addProperty("type", "unsubscribe")
        obj.addProperty("channel", channel)
        return gson.toJson(obj)
    }

    /**
     * Parses a server frame. Returns null for a frame this client does not model
     * (an unknown `type`, or malformed JSON), so an unrecognised future frame is
     * ignored rather than treated as fatal.
     */
    fun parseServerFrame(gson: Gson, text: String): ServerFrame? {
        val dto = try {
            gson.fromJson(text, ServerFrameDto::class.java)
        } catch (_: Exception) {
            null
        } ?: return null
        return when (dto.type) {
            "connected" -> ServerFrame.Connected
            "ack" -> ServerFrame.Ack(action = dto.action, channel = dto.channel)
            "event" -> dto.event?.let { e ->
                ServerFrame.Event(
                    RealtimeEvent(
                        id = e.id,
                        type = e.type,
                        channel = e.channel.orEmpty(),
                        payload = e.payload ?: JsonObject(),
                    ),
                )
            }
            "error" -> ServerFrame.Error(code = dto.error?.code, message = dto.error?.message)
            else -> null
        }
    }
}

/** A parsed server frame. */
internal sealed interface ServerFrame {
    data object Connected : ServerFrame
    data class Ack(val action: String?, val channel: String?) : ServerFrame
    data class Event(val event: RealtimeEvent) : ServerFrame
    data class Error(val code: String?, val message: String?) : ServerFrame
}

private data class ServerFrameDto(
    @SerializedName("type") val type: String? = null,
    @SerializedName("action") val action: String? = null,
    @SerializedName("channel") val channel: String? = null,
    @SerializedName("event") val event: EventDto? = null,
    @SerializedName("error") val error: ErrorDto? = null,
)

private data class EventDto(
    @SerializedName("id") val id: String,
    @SerializedName("type") val type: String,
    @SerializedName("channel") val channel: String? = null,
    @SerializedName("payload") val payload: JsonObject? = null,
)

private data class ErrorDto(
    @SerializedName("code") val code: String? = null,
    @SerializedName("message") val message: String? = null,
)
