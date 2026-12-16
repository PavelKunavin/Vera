package com.vera.core.realtime

import com.google.gson.JsonObject

/**
 * A realtime event delivered by the backend `realtime` module.
 *
 * [id] is stable for a given event, so a consumer can discard a duplicate: the
 * backend delivers at-least-once in spirit, never exactly-once. [payload] is the
 * event body (for example the `content_selected` payload) and is interpreted by
 * the consumer, which knows the event type it asked for.
 */
data class RealtimeEvent(
    val id: String,
    val type: String,
    val channel: String,
    val payload: JsonObject,
)

/**
 * A frame the realtime client reports to its collector. A connection can drop
 * and be re-established, so the consumer needs to know when a connection is live
 * (to re-fetch state that may have changed while disconnected) and when it is
 * lost, and not only about individual events.
 */
sealed interface RealtimeMessage {

    /**
     * The socket is connected and the requested channels are subscribed. A
     * consumer that relies on current state should re-fetch it here: events that
     * occurred while disconnected are not replayed.
     */
    data object Connected : RealtimeMessage

    /**
     * The socket closed or failed. The client will try to reconnect while the
     * collector is still active.
     */
    data object Disconnected : RealtimeMessage

    /** A delivered event. */
    data class Event(val event: RealtimeEvent) : RealtimeMessage
}

/**
 * Opens authenticated realtime connections to the backend.
 *
 * The backend authenticates a WebSocket once, at upgrade, with the same bearer
 * token as the REST API and sends it in the `Authorization` header (never in the
 * URL, so it does not leak into logs).
 */
interface RealtimeClient {

    /**
     * Connects with [token], subscribes to [channels] and emits every message
     * until the collecting coroutine is cancelled. The socket is closed when
     * collection ends. A dropped connection is retried with a bounded backoff
     * while the collector stays active, and each (re)connection emits
     * [RealtimeMessage.Connected] so the consumer can re-fetch current state.
     */
    fun messages(token: String, channels: List<String>): kotlinx.coroutines.flow.Flow<RealtimeMessage>
}
