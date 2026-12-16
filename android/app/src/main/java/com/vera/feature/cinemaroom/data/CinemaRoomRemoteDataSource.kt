package com.vera.feature.cinemaroom.data

import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomSelection

/**
 * The remote cinema room operations the repository needs.
 *
 * It is an interface so the repository's token and error-handling logic can be
 * unit-tested on the JVM with a fake, without HTTP. The concrete implementation
 * lives in [HttpCinemaRoomRemoteDataSource].
 */
interface CinemaRoomRemoteDataSource {

    /** GET /cinema-rooms with the given bearer token. */
    fun listRooms(token: String): List<CinemaRoomSummary>

    /** POST /cinema-rooms with the given bearer token. */
    fun createRoom(token: String, name: String): CinemaRoomSummary

    /** GET /cinema-rooms/{roomId} with the given bearer token. */
    fun getRoom(token: String, roomId: String): CinemaRoomDetails

    /**
     * PUT /cinema-rooms/{roomId}/selection with the given bearer token. A null
     * [contentId] clears the selection. Returns the new selection.
     */
    fun setSelection(token: String, roomId: String, contentId: String?): RoomSelection

    /**
     * PUT /cinema-rooms/{roomId}/film-manager with the given bearer token. The
     * body names the member to make the film manager. Returns the affected
     * member with their new role.
     */
    fun setFilmManager(token: String, roomId: String, accountId: String): RoomMember

    /**
     * DELETE /cinema-rooms/{roomId}/film-manager/{accountId} with the given
     * bearer token. Returns the affected member with their restored role.
     */
    fun revokeFilmManager(token: String, roomId: String, accountId: String): RoomMember
}
