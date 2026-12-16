package com.vera.feature.viewing.data

import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.PaymentStatus
import com.vera.feature.viewing.domain.SessionParticipant
import com.vera.feature.viewing.domain.SessionStatus
import com.vera.feature.viewing.domain.ViewingSession

/**
 * A scripted, in-memory [ViewingRemoteDataSource] for repository tests. It
 * records the token, idempotency key and arguments it was called with and can
 * fail per operation.
 */
class FakeViewingRemoteDataSource(
    var sessionsResult: List<ViewingSession> = emptyList(),
    var sessionResult: ViewingSession = SAMPLE_SESSION,
    var paymentResult: Payment = SAMPLE_PAYMENT,
    var participantResult: SessionParticipant = SAMPLE_PARTICIPANT,
    var sessionsError: Throwable? = null,
    var sessionError: Throwable? = null,
    var paymentError: Throwable? = null,
    var participantError: Throwable? = null,
) : ViewingRemoteDataSource {

    var lastToken: String? = null
        private set
    var lastRoomId: String? = null
        private set
    var lastSessionId: String? = null
        private set
    var lastPaymentId: String? = null
        private set
    var lastIdempotencyKey: String? = null
        private set
    var lastAmountMinor: Long? = null
        private set
    var lastCurrency: String? = null
        private set
    var lastTerritory: String? = null
        private set
    var createPaymentCalls = 0
        private set
    var simulateCalls = 0
        private set
    var confirmCalls = 0
        private set
    var startCalls = 0
        private set
    var endCalls = 0
        private set

    override fun listRoomSessions(token: String, roomId: String): List<ViewingSession> {
        lastToken = token
        lastRoomId = roomId
        sessionsError?.let { throw it }
        return sessionsResult
    }

    override fun getSession(token: String, sessionId: String): ViewingSession {
        lastToken = token
        lastSessionId = sessionId
        sessionError?.let { throw it }
        return sessionResult
    }

    override fun createSession(
        token: String,
        roomId: String,
        contentId: String,
        territory: String,
        expectedViewers: Int?,
        expectedDurationSeconds: Int?,
    ): ViewingSession {
        lastToken = token
        lastRoomId = roomId
        lastTerritory = territory
        sessionError?.let { throw it }
        return sessionResult
    }

    override fun createPayment(
        token: String,
        sessionId: String,
        amountMinor: Long,
        currency: String,
        idempotencyKey: String,
    ): Payment {
        lastToken = token
        lastSessionId = sessionId
        lastAmountMinor = amountMinor
        lastCurrency = currency
        lastIdempotencyKey = idempotencyKey
        createPaymentCalls++
        paymentError?.let { throw it }
        return paymentResult
    }

    override fun getPayment(token: String, paymentId: String): Payment {
        lastToken = token
        lastPaymentId = paymentId
        paymentError?.let { throw it }
        return paymentResult
    }

    override fun simulatePaymentSuccess(token: String, paymentId: String, idempotencyKey: String): Payment {
        lastToken = token
        lastPaymentId = paymentId
        lastIdempotencyKey = idempotencyKey
        simulateCalls++
        paymentError?.let { throw it }
        return paymentResult
    }

    override fun linkPayment(token: String, sessionId: String, paymentId: String): ViewingSession {
        lastToken = token
        lastSessionId = sessionId
        lastPaymentId = paymentId
        sessionError?.let { throw it }
        return sessionResult
    }

    override fun confirmPayment(token: String, sessionId: String): ViewingSession {
        lastToken = token
        lastSessionId = sessionId
        confirmCalls++
        sessionError?.let { throw it }
        return sessionResult
    }

    override fun startSession(token: String, sessionId: String): ViewingSession {
        lastToken = token
        lastSessionId = sessionId
        startCalls++
        sessionError?.let { throw it }
        return sessionResult
    }

    override fun endSession(token: String, sessionId: String): ViewingSession {
        lastToken = token
        lastSessionId = sessionId
        endCalls++
        sessionError?.let { throw it }
        return sessionResult
    }

    override fun joinSession(token: String, sessionId: String): SessionParticipant {
        lastToken = token
        lastSessionId = sessionId
        participantError?.let { throw it }
        return participantResult
    }

    companion object {
        const val OWNER_ID = "11111111-1111-1111-1111-111111111111"
        const val ROOM_ID = "22222222-2222-2222-2222-222222222222"
        const val CONTENT_ID = "44444444-4444-4444-4444-444444444444"
        const val SESSION_ID = "55555555-5555-5555-5555-555555555555"
        const val PAYMENT_ID = "66666666-6666-6666-6666-666666666666"

        val SAMPLE_SESSION = ViewingSession(
            id = SESSION_ID,
            roomId = ROOM_ID,
            contentId = CONTENT_ID,
            contentType = "movie",
            episodeId = null,
            organizerId = OWNER_ID,
            status = SessionStatus.PendingPayment,
            territory = "US",
            paymentId = null,
            license = null,
            createdAt = "2026-01-01T00:00:00Z",
            updatedAt = "2026-01-01T00:00:00Z",
            participants = emptyList(),
        )

        val SAMPLE_PAYMENT = Payment(
            id = PAYMENT_ID,
            payerId = OWNER_ID,
            viewingSessionId = SESSION_ID,
            amountMinor = 599L,
            currency = "USD",
            status = PaymentStatus.Paid,
            paidAt = "2026-01-01T00:00:05Z",
        )

        val SAMPLE_PARTICIPANT = SessionParticipant(
            accountId = OWNER_ID,
            role = "organizer",
            state = "active",
        )
    }
}
