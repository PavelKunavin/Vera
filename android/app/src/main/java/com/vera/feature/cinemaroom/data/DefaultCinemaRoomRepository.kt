package com.vera.feature.cinemaroom.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomError
import com.vera.feature.cinemaroom.domain.CinemaRoomRepository
import com.vera.feature.cinemaroom.domain.CinemaRoomResult
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import com.vera.feature.cinemaroom.domain.RoomSelection
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.emptyFlow
import kotlinx.coroutines.withContext

/**
 * Default [CinemaRoomRepository].
 *
 * It reads the session token from the existing [AuthTokenStorage] (the same
 * encrypted store the auth feature writes) and translates the transport-level
 * [ApiException]s into Android-independent [CinemaRoomError]s. It contains no UI
 * concerns and can be unit-tested with a fake remote data source and token store.
 *
 * Every operation runs on [ioDispatcher], so blocking OkHttp and storage access
 * never run on the UI thread; [CancellationException] is always rethrown.
 */
class DefaultCinemaRoomRepository(
    private val remote: CinemaRoomRemoteDataSource,
    private val tokenStorage: AuthTokenStorage,
    private val realtimeSource: RoomRealtimeSource? = null,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : CinemaRoomRepository {

    override suspend fun listRooms(): CinemaRoomResult<List<CinemaRoomSummary>> =
        runWithToken { token -> remote.listRooms(token) }

    override suspend fun createRoom(name: String): CinemaRoomResult<CinemaRoomSummary> =
        runWithToken { token -> remote.createRoom(token, name.trim()) }

    override suspend fun getRoom(roomId: String): CinemaRoomResult<CinemaRoomDetails> =
        runWithToken { token -> remote.getRoom(token, roomId) }

    override suspend fun setSelection(roomId: String, contentId: String?): CinemaRoomResult<RoomSelection> =
        runWithToken { token -> remote.setSelection(token, roomId, contentId) }

    override suspend fun setFilmManager(roomId: String, accountId: String): CinemaRoomResult<RoomMember> =
        runWithToken { token -> remote.setFilmManager(token, roomId, accountId) }

    override suspend fun revokeFilmManager(roomId: String, accountId: String): CinemaRoomResult<RoomMember> =
        runWithToken { token -> remote.revokeFilmManager(token, roomId, accountId) }

    override fun roomSignals(roomId: String): Flow<RoomRealtimeSignal> =
        realtimeSource?.signals(roomId) ?: emptyFlow()

    private suspend fun <T> runWithToken(
        block: (token: String) -> T,
    ): CinemaRoomResult<T> = withContext(ioDispatcher) {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            // A corrupt/undecryptable token store is treated as "no session".
            null
        }
        if (token == null) {
            return@withContext CinemaRoomResult.Failure(CinemaRoomError.NoSession)
        }
        try {
            CinemaRoomResult.Success(block(token))
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (api: ApiException) {
            CinemaRoomResult.Failure(api.toCinemaRoomError())
        } catch (_: Exception) {
            // Any unexpected failure (JSON, transport) becomes a visible error
            // instead of propagating and terminating the app.
            CinemaRoomResult.Failure(CinemaRoomError.Server)
        }
    }

    /**
     * Maps a transport failure to a domain error. 404 and 403 are distinguished
     * by the backend's stable error envelope codes, because [ApiException.Validation]
     * intentionally carries no HTTP status.
     */
    private fun ApiException.toCinemaRoomError(): CinemaRoomError = when (this) {
        is ApiException.Unauthorized -> CinemaRoomError.Unauthorized
        is ApiException.Network -> CinemaRoomError.Network
        is ApiException.Server -> CinemaRoomError.Server
        is ApiException.Validation -> when (code) {
            "not_found", "invalid_invite" -> CinemaRoomError.NotFound
            "forbidden" -> CinemaRoomError.Forbidden
            else -> CinemaRoomError.Validation(code = code, message = message)
        }
    }
}
