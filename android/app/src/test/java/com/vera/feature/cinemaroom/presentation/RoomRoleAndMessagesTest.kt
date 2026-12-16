package com.vera.feature.cinemaroom.presentation

import com.vera.feature.cinemaroom.domain.CinemaRoomError
import com.vera.feature.cinemaroom.domain.RoomRole
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM unit tests for the cinema room role mapping and the selection-error
 * messages. They cover the film-manager delegation on the client side and the
 * truthful surfacing of the concrete refusal causes the backend returns.
 */
class RoomRoleAndMessagesTest {

    @Test
    fun `the film manager wire value maps to a role`() {
        assertEquals(RoomRole.FilmManager, RoomRole.fromWire("film_manager"))
    }

    @Test
    fun `an unknown wire value maps to Unknown`() {
        assertEquals(RoomRole.Unknown, RoomRole.fromWire("some_future_role"))
        assertEquals(RoomRole.Unknown, RoomRole.fromWire(null))
    }

    @Test
    fun `only the owner and the film manager may choose a film`() {
        assertTrue(RoomRole.Owner.canChooseFilm)
        assertTrue(RoomRole.FilmManager.canChooseFilm)
        assertFalse(RoomRole.Member.canChooseFilm)
        assertFalse(RoomRole.Unknown.canChooseFilm)
    }

    @Test
    fun `a busy room is reported truthfully`() {
        val message = CinemaRoomError.Validation(code = "session_active", message = "x").toUserMessage()
        assertTrue(message.contains("session"))
        assertFalse(message == "Please check your input and try again.")
    }

    @Test
    fun `an unavailable film is reported truthfully`() {
        val message = CinemaRoomError.Validation(code = "content_unavailable", message = "x").toUserMessage()
        assertTrue(message.contains("not available"))
    }

    @Test
    fun `a refused delegation is reported truthfully`() {
        val message = CinemaRoomError.Validation(code = "not_delegatable", message = "x").toUserMessage()
        assertTrue(message.contains("film manager"))
    }

    @Test
    fun `every room role has a distinct list label`() {
        assertEquals("Owner", RoomRole.Owner.toLabel())
        assertEquals("Film manager", RoomRole.FilmManager.toLabel())
        assertEquals("Member", RoomRole.Member.toLabel())
    }

    @Test
    fun `only the owner may manage the film manager`() {
        // The management right is derived from ownership, not from the film
        // manager role, so a delegated film manager cannot re-delegate.
        val ownerState = stateWith(ownerId = "owner-1", currentUserId = "owner-1")
        assertTrue(ownerState.canManageFilmManager)

        val managerState = stateWith(ownerId = "owner-1", currentUserId = "manager-1")
        assertFalse(managerState.canManageFilmManager)
    }

    private fun stateWith(
        ownerId: String,
        currentUserId: String,
    ): CinemaRoomUiState.RoomDetailsState = CinemaRoomUiState.RoomDetailsState(
        roomId = "room-1",
        details = com.vera.feature.cinemaroom.domain.CinemaRoomDetails(
            id = "room-1",
            name = "Room",
            ownerId = ownerId,
            createdAt = "",
            members = listOf(
                com.vera.feature.cinemaroom.domain.RoomMember(accountId = ownerId, role = RoomRole.Owner, joinedAt = null),
                com.vera.feature.cinemaroom.domain.RoomMember(accountId = "manager-1", role = RoomRole.FilmManager, joinedAt = null),
            ),
        ),
        currentUserId = currentUserId,
    )
}
