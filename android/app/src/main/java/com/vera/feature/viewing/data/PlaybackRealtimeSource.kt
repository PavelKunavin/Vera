package com.vera.feature.viewing.data

import com.vera.feature.viewing.domain.PlaybackState
import kotlinx.coroutines.flow.Flow

/**
 * A signal from a viewing session's realtime channel (`session:{id}`).
 *
 * [Connected] is emitted on every (re)connect, so the consumer re-fetches the
 * authoritative playback snapshot: an event that occurred while the client was
 * disconnected is not replayed. [Playback] carries a playback change (started,
 * paused, seeked) delivered by the backend; [SessionChanged] carries a session
 * lifecycle change (for example ended), so the consumer can leave the player.
 */
sealed interface PlaybackRealtimeSignal {
    data object Connected : PlaybackRealtimeSignal
    data class Playback(val event: PlaybackState) : PlaybackRealtimeSignal
    data class SessionChanged(val status: String) : PlaybackRealtimeSignal
}

/**
 * Provides a stream of a session's realtime signals. It is an interface so the
 * repository/ViewModel can be unit-tested on the JVM with a fake, without a
 * socket. The concrete implementation owns the WebSocket client and the token
 * store. A source with no session (or no realtime client) yields an empty stream
 * rather than failing.
 */
interface PlaybackRealtimeSource {

    /** Emits every signal of [sessionId] until the collector is cancelled. */
    fun signals(sessionId: String): Flow<PlaybackRealtimeSignal>
}
