package com.vera.feature.cinemaroom.domain

/**
 * The cinema room contract used by the presentation layer. Implementations live
 * in the data layer and own HTTP and the session token.
 *
 * All functions are suspend so callers can cancel them with their coroutine
 * scope; none of them block the main thread.
 */
interface CinemaRoomRepository {

    /** Lists the rooms the signed-in account is a member of. */
    suspend fun listRooms(): CinemaRoomResult<List<CinemaRoomSummary>>

    /** Creates a room owned by the signed-in account. */
    suspend fun createRoom(name: String): CinemaRoomResult<CinemaRoomSummary>

    /** Loads a room and its members; only members may read it. */
    suspend fun getRoom(roomId: String): CinemaRoomResult<CinemaRoomDetails>

    /**
     * Sets or clears the room's current film selection. The room owner and a
     * film manager may do this; the backend enforces it and refuses a change
     * while a viewing session is in progress. Passing null clears the selection.
     * The returned [RoomSelection] reflects the new state and its bumped version.
     */
    suspend fun setSelection(roomId: String, contentId: String?): CinemaRoomResult<RoomSelection>

    /**
     * Makes [accountId] the room's film manager. Only the room owner may do this;
     * the backend enforces it and refuses a non-member, the owner itself, or a
     * role change that is not permitted. The returned [RoomMember] carries the
     * affected member with their new role.
     */
    suspend fun setFilmManager(roomId: String, accountId: String): CinemaRoomResult<RoomMember>

    /**
     * Returns the room's film manager to a regular member. Only the room owner
     * may do this; the backend enforces it. The returned [RoomMember] carries the
     * affected member with their restored role.
     */
    suspend fun revokeFilmManager(roomId: String, accountId: String): CinemaRoomResult<RoomMember>

    /**
     * Streams a room's realtime signals while the returned flow is collected: a
     * [RoomRealtimeSignal.Connected] on every (re)connection (so the consumer can
     * re-fetch the room's current state) and a [RoomRealtimeSignal.Selection] on
     * every selection change. Emits nothing when no session is stored.
     */
    fun roomSignals(roomId: String): kotlinx.coroutines.flow.Flow<RoomRealtimeSignal>
}
