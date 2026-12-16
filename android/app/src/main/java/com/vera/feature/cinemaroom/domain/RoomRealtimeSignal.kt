package com.vera.feature.cinemaroom.domain

/**
 * A signal from a room's realtime channel.
 *
 * [Connected] is emitted every time the channel (re)connects, so the consumer can
 * re-fetch the room's current state: an event that occurred while the client was
 * disconnected is not replayed by the backend.
 */
sealed interface RoomRealtimeSignal {
    data object Connected : RoomRealtimeSignal
    data class Selection(val update: RoomSelectionUpdate) : RoomRealtimeSignal
}
