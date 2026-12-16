package com.vera.feature.viewing.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.viewing.domain.PlaybackConflict
import com.vera.feature.viewing.domain.PlaybackRepository
import com.vera.feature.viewing.domain.PlaybackSnapshot
import com.vera.feature.viewing.domain.PlaybackSource
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Default [PlaybackRepository].
 *
 * It reads the session token from the existing encrypted [AuthTokenStorage] and
 * translates transport failures into Android-independent [ViewingError]s. A
 * revision conflict is surfaced as [PlaybackConflict] (a [ViewingError] subtype)
 * carrying the server's current state, so the presentation layer can
 * resynchronise without a further round trip.
 *
 * Every operation runs on [ioDispatcher]; [CancellationException] is rethrown.
 */
class DefaultPlaybackRepository(
    private val remote: PlaybackRemoteDataSource,
    private val tokenStorage: AuthTokenStorage,
    /**
     * Builds the absolute URL of a session's video stream. It is supplied by the
     * composition root (which owns the base URL), so the repository never
     * hard-codes the backend location.
     */
    private val videoUrl: (sessionId: String) -> String,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : PlaybackRepository {

    override suspend fun getPlayback(sessionId: String): ViewingResult<PlaybackSnapshot> =
        runWithToken { token -> remote.getPlayback(token, sessionId) }

    override suspend fun play(
        sessionId: String,
        expectedRevision: Long,
        idempotencyKey: String?,
    ): ViewingResult<PlaybackState> =
        runWithToken { token -> remote.play(token, sessionId, expectedRevision, idempotencyKey) }

    override suspend fun pause(
        sessionId: String,
        expectedRevision: Long,
        idempotencyKey: String?,
    ): ViewingResult<PlaybackState> =
        runWithToken { token -> remote.pause(token, sessionId, expectedRevision, idempotencyKey) }

    override suspend fun seek(
        sessionId: String,
        expectedRevision: Long,
        positionMs: Long,
        idempotencyKey: String?,
    ): ViewingResult<PlaybackState> =
        runWithToken { token -> remote.seek(token, sessionId, expectedRevision, positionMs, idempotencyKey) }

    /**
     * Resolves the video URL and its auth header. The token is read from the same
     * store, so the player authenticates exactly like the REST calls and the token
     * is never exposed to the UI beyond the header map the player consumes.
     */
    override suspend fun videoSource(sessionId: String): ViewingResult<PlaybackSource> =
        runWithToken { token ->
            PlaybackSource(
                url = videoUrl(sessionId),
                headers = mapOf("Authorization" to "Bearer $token"),
            )
        }

    private suspend fun <T> runWithToken(block: (token: String) -> T): ViewingResult<T> = withContext(ioDispatcher) {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            null
        }
        if (token == null) {
            return@withContext ViewingResult.Failure(ViewingError.NoSession)
        }
        try {
            ViewingResult.Success(block(token))
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (conflict: PlaybackRemoteConflict) {
            ViewingResult.Failure(PlaybackConflict(conflict.current))
        } catch (api: ApiException) {
            ViewingResult.Failure(api.toPlaybackError())
        } catch (_: Exception) {
            ViewingResult.Failure(ViewingError.Server)
        }
    }

    /**
     * Maps a transport failure to a domain error. 404, 403 and the playback
     * conflicts are distinguished by the backend's stable envelope codes.
     */
    private fun ApiException.toPlaybackError(): ViewingError = when (this) {
        is ApiException.Unauthorized -> ViewingError.Unauthorized
        is ApiException.Network -> ViewingError.Network
        is ApiException.Server -> ViewingError.Server
        is ApiException.Validation -> when (code) {
            "not_found" -> ViewingError.NotFound
            "forbidden" -> ViewingError.Forbidden
            "playback_unavailable" -> ViewingError.Conflict(code = code, message = message)
            else -> ViewingError.Validation(code = code, message = message)
        }
    }
}
