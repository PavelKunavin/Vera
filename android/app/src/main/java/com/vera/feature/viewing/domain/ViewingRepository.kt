package com.vera.feature.viewing.domain

/**
 * The viewing + billing contract used by the presentation layer. Implementations
 * live in the data layer and own token persistence and HTTP.
 *
 * The operations map one-to-one onto backend endpoints: creating a session,
 * creating a simulated payment for it, reading and confirming it, joining a
 * session, and starting/ending it. Orchestrating them into the single
 * "watch together" flow is the presentation layer's job, so each step can be
 * retried or shown independently.
 */
interface ViewingRepository {

    /** Lists a room's sessions, newest first. Members only. */
    suspend fun listRoomSessions(roomId: String): ViewingResult<List<ViewingSession>>

    /** Loads one session with its participants. Members of its room only. */
    suspend fun getSession(sessionId: String): ViewingResult<ViewingSession>

    /**
     * Creates a session for [contentId] in [roomId] as the organiser. The
     * backend rejects content that has no known duration or no available
     * licence.
     */
    suspend fun createSession(
        roomId: String,
        contentId: String,
        territory: String,
        expectedViewers: Int? = null,
        expectedDurationSeconds: Int? = null,
    ): ViewingResult<ViewingSession>

    /**
     * Creates a simulated payment for [sessionId]. [idempotencyKey] makes a
     * retried call return the original payment instead of creating a duplicate,
     * so it must be stable across retries of the same attempt.
     */
    suspend fun createPayment(
        sessionId: String,
        amountMinor: Long,
        currency: String,
        idempotencyKey: String,
    ): ViewingResult<Payment>

    /** Loads one payment (its own payer only). */
    suspend fun getPayment(paymentId: String): ViewingResult<Payment>

    /**
     * Records a successful simulated payment. [idempotencyKey] must be stable
     * across retries of the same attempt.
     */
    suspend fun simulatePaymentSuccess(paymentId: String, idempotencyKey: String): ViewingResult<Payment>

    /** Links an existing payment to the session (organiser only). */
    suspend fun linkPayment(sessionId: String, paymentId: String): ViewingResult<ViewingSession>

    /** Confirms a linked, paid payment, moving the session to ready. */
    suspend fun confirmPayment(sessionId: String): ViewingResult<ViewingSession>

    /** Starts a ready session (organiser only). */
    suspend fun startSession(sessionId: String): ViewingResult<ViewingSession>

    /** Ends a running session (organiser only). */
    suspend fun endSession(sessionId: String): ViewingResult<ViewingSession>

    /** Joins a session as a participant (free for room members). */
    suspend fun joinSession(sessionId: String): ViewingResult<SessionParticipant>
}
