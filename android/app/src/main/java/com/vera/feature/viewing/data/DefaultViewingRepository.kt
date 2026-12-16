package com.vera.feature.viewing.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.SessionParticipant
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingRepository
import com.vera.feature.viewing.domain.ViewingResult
import com.vera.feature.viewing.domain.ViewingSession
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Default [ViewingRepository].
 *
 * It reads the session token from the existing [AuthTokenStorage] (the same
 * encrypted store the auth feature writes) and translates transport-level
 * [ApiException]s into Android-independent [ViewingError]s. It contains no UI
 * concerns and can be unit-tested with a fake remote data source and token store.
 *
 * Every operation runs on [ioDispatcher], so blocking OkHttp and storage access
 * never run on the UI thread; [CancellationException] is always rethrown.
 */
class DefaultViewingRepository(
    private val remote: ViewingRemoteDataSource,
    private val tokenStorage: AuthTokenStorage,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : ViewingRepository {

    override suspend fun listRoomSessions(roomId: String): ViewingResult<List<ViewingSession>> =
        runWithToken { token -> remote.listRoomSessions(token, roomId) }

    override suspend fun getSession(sessionId: String): ViewingResult<ViewingSession> =
        runWithToken { token -> remote.getSession(token, sessionId) }

    override suspend fun createSession(
        roomId: String,
        contentId: String,
        territory: String,
        expectedViewers: Int?,
        expectedDurationSeconds: Int?,
    ): ViewingResult<ViewingSession> =
        runWithToken { token ->
            remote.createSession(token, roomId, contentId, territory, expectedViewers, expectedDurationSeconds)
        }

    override suspend fun createPayment(
        sessionId: String,
        amountMinor: Long,
        currency: String,
        idempotencyKey: String,
    ): ViewingResult<Payment> =
        runWithToken { token -> remote.createPayment(token, sessionId, amountMinor, currency, idempotencyKey) }

    override suspend fun getPayment(paymentId: String): ViewingResult<Payment> =
        runWithToken { token -> remote.getPayment(token, paymentId) }

    override suspend fun simulatePaymentSuccess(paymentId: String, idempotencyKey: String): ViewingResult<Payment> =
        runWithToken { token -> remote.simulatePaymentSuccess(token, paymentId, idempotencyKey) }

    override suspend fun linkPayment(sessionId: String, paymentId: String): ViewingResult<ViewingSession> =
        runWithToken { token -> remote.linkPayment(token, sessionId, paymentId) }

    override suspend fun confirmPayment(sessionId: String): ViewingResult<ViewingSession> =
        runWithToken { token -> remote.confirmPayment(token, sessionId) }

    override suspend fun startSession(sessionId: String): ViewingResult<ViewingSession> =
        runWithToken { token -> remote.startSession(token, sessionId) }

    override suspend fun endSession(sessionId: String): ViewingResult<ViewingSession> =
        runWithToken { token -> remote.endSession(token, sessionId) }

    override suspend fun joinSession(sessionId: String): ViewingResult<SessionParticipant> =
        runWithToken { token -> remote.joinSession(token, sessionId) }

    private suspend fun <T> runWithToken(
        block: (token: String) -> T,
    ): ViewingResult<T> = withContext(ioDispatcher) {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            // A corrupt/undecryptable token store is treated as "no session".
            null
        }
        if (token == null) {
            return@withContext ViewingResult.Failure(ViewingError.NoSession)
        }
        try {
            ViewingResult.Success(block(token))
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (api: ApiException) {
            ViewingResult.Failure(api.toViewingError())
        } catch (_: Exception) {
            // Any unexpected failure (JSON, transport) becomes a visible error
            // instead of propagating and terminating the app.
            ViewingResult.Failure(ViewingError.Server)
        }
    }

    /**
     * Maps a transport failure to a domain error. 404, 403 and 409 are
     * distinguished by the backend's stable error envelope codes, because
     * [ApiException.Validation] intentionally carries no HTTP status.
     */
    private fun ApiException.toViewingError(): ViewingError = when (this) {
        is ApiException.Unauthorized -> ViewingError.Unauthorized
        is ApiException.Network -> ViewingError.Network
        is ApiException.Server -> ViewingError.Server
        is ApiException.Validation -> when (code) {
            "not_found", "content_unavailable" -> ViewingError.NotFound
            "forbidden", "room_access_denied" -> ViewingError.Forbidden
            "invalid_transition", "payment_not_linked", "payment_mismatch",
            "payment_not_paid", "session_expired", "participant_limit",
            "session_not_joinable", "organizer_cannot_leave", "idempotency_conflict",
            "playback_unavailable", "playback_conflict" -> ViewingError.Conflict(code = code, message = message)
            else -> ViewingError.Validation(code = code, message = message)
        }
    }
}
