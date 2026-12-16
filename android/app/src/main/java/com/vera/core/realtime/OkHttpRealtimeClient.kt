package com.vera.core.realtime

import com.google.gson.Gson
import com.vera.core.network.HttpClient
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.channelFlow
import kotlinx.coroutines.isActive
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener

/**
 * The OkHttp-backed [RealtimeClient].
 *
 * It reuses the shared [HttpClient] (the same OkHttp instance, pool and timeouts
 * as the REST calls), and builds the upgrade request with [HttpClient.newRequest]
 * so the bearer token travels in the `Authorization` header exactly like the
 * other APIs and never in the URL.
 *
 * Connection lifecycle: the returned flow stays active until it is cancelled,
 * re-connecting with a bounded backoff after a drop. Each (re)connection emits
 * [RealtimeMessage.Connected] so the consumer re-fetches current state, because
 * events missed while disconnected are not replayed. The socket is closed when
 * collection ends.
 */
class OkHttpRealtimeClient(
    http: HttpClient,
    private val gson: Gson,
    private val backoffMillis: List<Long> = DEFAULT_BACKOFF,
) : RealtimeClient {

    private val http = http

    override fun messages(token: String, channels: List<String>): Flow<RealtimeMessage> = channelFlow {
        var attempt = 0
        while (isActive) {
            val closed = CompletableDeferred<Unit>()
            val listener = Listener(
                channels = channels,
                onConnected = {
                    attempt = 0
                    trySend(RealtimeMessage.Connected)
                },
                onEvent = { event -> trySend(RealtimeMessage.Event(event)) },
                onClosed = { closed.complete(Unit) },
            )

            val request: Request = http.newRequest(path = "/realtime", method = "GET", bearerToken = token)
            val socket = http.openWebSocket(request, listener)
            try {
                closed.await()
            } finally {
                // Cancellation or a closed socket: drop it either way.
                socket.cancel()
            }

            if (!isActive) break
            trySend(RealtimeMessage.Disconnected)

            val wait = backoffMillis[attempt.coerceAtMost(backoffMillis.lastIndex)]
            attempt++
            delay(wait)
        }
    }

    /** Reports socket lifecycle back to the producer, keeping the parsing out of the flow body. */
    private inner class Listener(
        private val channels: List<String>,
        private val onConnected: () -> Unit,
        private val onEvent: (RealtimeEvent) -> Unit,
        private val onClosed: () -> Unit,
    ) : WebSocketListener() {

        override fun onOpen(webSocket: WebSocket, response: Response) {
            // The server sends a "connected" frame as soon as it accepts; the
            // subscriptions are sent immediately and are processed after it.
            for (channel in channels) {
                webSocket.send(RealtimeProtocol.subscribeFrame(gson, channel))
            }
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            when (val frame = RealtimeProtocol.parseServerFrame(gson, text)) {
                is ServerFrame.Connected -> onConnected()
                is ServerFrame.Event -> onEvent(frame.event)
                is ServerFrame.Ack, is ServerFrame.Error, null -> Unit
            }
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(NORMAL_CLOSURE, null)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            onClosed()
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            onClosed()
        }
    }

    private companion object {
        const val NORMAL_CLOSURE = 1000

        /** Bounded, capped backoff: 1s, 2s, 5s, 10s, then a steady 30s. */
        val DEFAULT_BACKOFF = listOf(1_000L, 2_000L, 5_000L, 10_000L, 30_000L)
    }
}
