package com.vera.feature.viewing.data

import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.SessionParticipant
import com.vera.feature.viewing.domain.ViewingSession

/**
 * The remote viewing + billing operations the repository needs. It is an
 * interface so the repository's token and error-mapping logic can be unit-tested
 * on the JVM with a fake, without HTTP. The concrete implementation lives in
 * [HttpViewingRemoteDataSource]. Every call carries the bearer token the
 * repository supplies; all of these endpoints require a session.
 */
interface ViewingRemoteDataSource {

    /** GET /cinema-rooms/{roomId}/viewing-sessions. */
    fun listRoomSessions(token: String, roomId: String): List<ViewingSession>

    /** GET /viewing-sessions/{sessionId}. */
    fun getSession(token: String, sessionId: String): ViewingSession

    /** POST /viewing-sessions. */
    fun createSession(
        token: String,
        roomId: String,
        contentId: String,
        territory: String,
        expectedViewers: Int?,
        expectedDurationSeconds: Int?,
    ): ViewingSession

    /** POST /payments with the given idempotency key. */
    fun createPayment(
        token: String,
        sessionId: String,
        amountMinor: Long,
        currency: String,
        idempotencyKey: String,
    ): Payment

    /** GET /payments/{paymentId}. */
    fun getPayment(token: String, paymentId: String): Payment

    /** POST /payments/{paymentId}/simulate/success with the given idempotency key. */
    fun simulatePaymentSuccess(token: String, paymentId: String, idempotencyKey: String): Payment

    /** POST /viewing-sessions/{sessionId}/payment. */
    fun linkPayment(token: String, sessionId: String, paymentId: String): ViewingSession

    /** POST /viewing-sessions/{sessionId}/payment/confirm. */
    fun confirmPayment(token: String, sessionId: String): ViewingSession

    /** POST /viewing-sessions/{sessionId}/start. */
    fun startSession(token: String, sessionId: String): ViewingSession

    /** POST /viewing-sessions/{sessionId}/end. */
    fun endSession(token: String, sessionId: String): ViewingSession

    /** POST /viewing-sessions/{sessionId}/participants. */
    fun joinSession(token: String, sessionId: String): SessionParticipant
}
