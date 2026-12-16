package com.vera.feature.cinemaroom.data

import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import kotlinx.coroutines.flow.Flow

/**
 * Provides a stream of a room's realtime signals.
 *
 * It is an interface so the repository's token handling and the ViewModel's
 * reconciliation can be unit-tested on the JVM with a fake, without a socket. The
 * concrete implementation lives in [HttpRoomRealtimeSource], which owns the
 * WebSocket client and the token store. A source with no session (or no realtime
 * client wired) yields an empty stream rather than failing.
 */
interface RoomRealtimeSource {

    /** Emits every signal of [roomId] until the collector is cancelled. */
    fun signals(roomId: String): Flow<RoomRealtimeSignal>
}
