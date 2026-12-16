package com.vera.feature.cinemaroom.presentation

import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomRepository
import com.vera.feature.cinemaroom.domain.CinemaRoomResult
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import com.vera.feature.cinemaroom.domain.RoomRole
import com.vera.feature.cinemaroom.domain.RoomSelection
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow

/**
 * A scripted, in-memory [CinemaRoomRepository] for ViewModel tests. Each call can
 * return a success value or a failure, and the number of calls is recorded so
 * resubmission can be asserted.
 */
class FakeCinemaRoomRepository(
    var listResult: CinemaRoomResult<List<CinemaRoomSummary>> = CinemaRoomResult.Success(emptyList()),
    var createResult: CinemaRoomResult<CinemaRoomSummary> = CinemaRoomResult.Success(SAMPLE_SUMMARY),
    var getResult: CinemaRoomResult<CinemaRoomDetails> = CinemaRoomResult.Success(SAMPLE_DETAILS),
    var setSelectionResult: CinemaRoomResult<RoomSelection> = CinemaRoomResult.Success(SAMPLE_SELECTION),
    var setFilmManagerResult: CinemaRoomResult<RoomMember> = CinemaRoomResult.Success(SAMPLE_MEMBER),
    var revokeFilmManagerResult: CinemaRoomResult<RoomMember> = CinemaRoomResult.Success(SAMPLE_MEMBER),
    var listThrows: Throwable? = null,
    var createThrows: Throwable? = null,
    var getThrows: Throwable? = null,
    var setSelectionThrows: Throwable? = null,
    var setFilmManagerThrows: Throwable? = null,
    var revokeFilmManagerThrows: Throwable? = null,
) : CinemaRoomRepository {

    var listCalls = 0
        private set
    var createCalls = 0
        private set
    var getCalls = 0
        private set
    var setSelectionCalls = 0
        private set
    var setFilmManagerCalls = 0
        private set
    var revokeFilmManagerCalls = 0
        private set
    var lastCreatedName: String? = null
        private set
    var lastRequestedRoomId: String? = null
        private set
    var lastSelectionContentId: String? = null
        private set
    var lastSelectionContentIdSet = false
        private set
    var lastFilmManagerAccountId: String? = null
        private set

    /** The signal stream served by [roomSignals]; tests push signals into it. */
    val signals = MutableSharedFlow<RoomRealtimeSignal>(extraBufferCapacity = 16)

    override suspend fun listRooms(): CinemaRoomResult<List<CinemaRoomSummary>> {
        listCalls++
        listThrows?.let { throw it }
        return listResult
    }

    override suspend fun createRoom(name: String): CinemaRoomResult<CinemaRoomSummary> {
        createCalls++
        lastCreatedName = name
        createThrows?.let { throw it }
        return createResult
    }

    override suspend fun getRoom(roomId: String): CinemaRoomResult<CinemaRoomDetails> {
        getCalls++
        lastRequestedRoomId = roomId
        getThrows?.let { throw it }
        return getResult
    }

    override suspend fun setSelection(roomId: String, contentId: String?): CinemaRoomResult<RoomSelection> {
        setSelectionCalls++
        lastRequestedRoomId = roomId
        lastSelectionContentId = contentId
        lastSelectionContentIdSet = true
        setSelectionThrows?.let { throw it }
        return setSelectionResult
    }

    override suspend fun setFilmManager(roomId: String, accountId: String): CinemaRoomResult<RoomMember> {
        setFilmManagerCalls++
        lastRequestedRoomId = roomId
        lastFilmManagerAccountId = accountId
        setFilmManagerThrows?.let { throw it }
        return setFilmManagerResult
    }

    override suspend fun revokeFilmManager(roomId: String, accountId: String): CinemaRoomResult<RoomMember> {
        revokeFilmManagerCalls++
        lastRequestedRoomId = roomId
        lastFilmManagerAccountId = accountId
        revokeFilmManagerThrows?.let { throw it }
        return revokeFilmManagerResult
    }

    override fun roomSignals(roomId: String): Flow<RoomRealtimeSignal> = signals

    companion object {
        const val OWNER_ID = "11111111-1111-1111-1111-111111111111"
        const val CONTENT_ID = "44444444-4444-4444-4444-444444444444"

        val SAMPLE_SUMMARY = com.vera.feature.cinemaroom.domain.CinemaRoomSummary(
            id = "22222222-2222-2222-2222-222222222222",
            name = "Cozy Cinema",
            ownerId = OWNER_ID,
            createdAt = "2026-01-01T00:00:00Z",
            role = com.vera.feature.cinemaroom.domain.RoomRole.Owner,
        )

        val SAMPLE_DETAILS = CinemaRoomDetails(
            id = SAMPLE_SUMMARY.id,
            name = SAMPLE_SUMMARY.name,
            ownerId = SAMPLE_SUMMARY.ownerId,
            createdAt = SAMPLE_SUMMARY.createdAt,
            members = listOf(
                com.vera.feature.cinemaroom.domain.RoomMember(
                    accountId = OWNER_ID,
                    role = com.vera.feature.cinemaroom.domain.RoomRole.Owner,
                    joinedAt = "2026-01-01T00:00:00Z",
                ),
            ),
        )

        val SAMPLE_SELECTION = RoomSelection(
            contentId = CONTENT_ID,
            version = 1,
            selectedAt = "2026-01-02T00:00:00Z",
        )

        const val OTHER_MEMBER_ID = "33333333-3333-3333-3333-333333333333"

        val SAMPLE_MEMBER = RoomMember(
            accountId = OTHER_MEMBER_ID,
            role = RoomRole.Member,
            joinedAt = "2026-01-02T00:00:00Z",
        )
    }
}
