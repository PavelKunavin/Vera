package com.vera.feature.cinemaroom.data

import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomRole
import com.vera.feature.cinemaroom.domain.RoomSelection

/**
 * A scripted, in-memory [CinemaRoomRemoteDataSource] for repository tests. It
 * records the token it was called with and can be made to fail per operation.
 */
class FakeCinemaRoomRemoteDataSource(
    var roomsResult: List<CinemaRoomSummary> = emptyList(),
    var createResult: CinemaRoomSummary = SAMPLE_SUMMARY,
    var getResult: CinemaRoomDetails = SAMPLE_DETAILS,
    var selectionResult: RoomSelection = SAMPLE_SELECTION,
    var setFilmManagerResult: RoomMember = SAMPLE_MEMBER,
    var revokeFilmManagerResult: RoomMember = SAMPLE_MEMBER,
    var listError: Throwable? = null,
    var createError: Throwable? = null,
    var getError: Throwable? = null,
    var selectionError: Throwable? = null,
    var setFilmManagerError: Throwable? = null,
    var revokeFilmManagerError: Throwable? = null,
) : CinemaRoomRemoteDataSource {

    var lastToken: String? = null
        private set
    var listCalls = 0
        private set
    var createCalls = 0
        private set
    var lastCreatedName: String? = null
        private set
    var lastRequestedRoomId: String? = null
        private set
    var lastSelectionContentId: String? = null
        private set
    var lastSelectionContentIdSet = false
        private set
    var setFilmManagerCalls = 0
        private set
    var revokeFilmManagerCalls = 0
        private set
    var lastFilmManagerAccountId: String? = null
        private set

    override fun listRooms(token: String): List<CinemaRoomSummary> {
        lastToken = token
        listCalls++
        listError?.let { throw it }
        return roomsResult
    }

    override fun createRoom(token: String, name: String): CinemaRoomSummary {
        lastToken = token
        createCalls++
        lastCreatedName = name
        createError?.let { throw it }
        return createResult
    }

    override fun getRoom(token: String, roomId: String): CinemaRoomDetails {
        lastToken = token
        lastRequestedRoomId = roomId
        getError?.let { throw it }
        return getResult
    }

    override fun setSelection(token: String, roomId: String, contentId: String?): RoomSelection {
        lastToken = token
        lastRequestedRoomId = roomId
        lastSelectionContentId = contentId
        lastSelectionContentIdSet = true
        selectionError?.let { throw it }
        return selectionResult
    }

    override fun setFilmManager(token: String, roomId: String, accountId: String): RoomMember {
        lastToken = token
        lastRequestedRoomId = roomId
        lastFilmManagerAccountId = accountId
        setFilmManagerCalls++
        setFilmManagerError?.let { throw it }
        return setFilmManagerResult
    }

    override fun revokeFilmManager(token: String, roomId: String, accountId: String): RoomMember {
        lastToken = token
        lastRequestedRoomId = roomId
        lastFilmManagerAccountId = accountId
        revokeFilmManagerCalls++
        revokeFilmManagerError?.let { throw it }
        return revokeFilmManagerResult
    }

    companion object {
        const val OWNER_ID = "11111111-1111-1111-1111-111111111111"
        const val CONTENT_ID = "44444444-4444-4444-4444-444444444444"

        val SAMPLE_MEMBER = RoomMember(
            accountId = "33333333-3333-3333-3333-333333333333",
            role = RoomRole.Member,
            joinedAt = "2026-01-02T00:00:00Z",
        )

        val SAMPLE_SUMMARY = CinemaRoomSummary(
            id = "22222222-2222-2222-2222-222222222222",
            name = "Cozy Cinema",
            ownerId = OWNER_ID,
            createdAt = "2026-01-01T00:00:00Z",
            role = RoomRole.Owner,
        )

        val SAMPLE_SELECTION = RoomSelection(
            contentId = CONTENT_ID,
            version = 1,
            selectedAt = "2026-01-02T00:00:00Z",
        )

        val SAMPLE_DETAILS = CinemaRoomDetails(
            id = SAMPLE_SUMMARY.id,
            name = SAMPLE_SUMMARY.name,
            ownerId = SAMPLE_SUMMARY.ownerId,
            createdAt = SAMPLE_SUMMARY.createdAt,
            members = listOf(
                RoomMember(accountId = OWNER_ID, role = RoomRole.Owner, joinedAt = "2026-01-01T00:00:00Z"),
                RoomMember(accountId = "33333333-3333-3333-3333-333333333333", role = RoomRole.Member, joinedAt = "2026-01-02T00:00:00Z"),
            ),
        )
    }
}
