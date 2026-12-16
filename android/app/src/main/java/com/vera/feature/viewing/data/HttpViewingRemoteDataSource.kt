package com.vera.feature.viewing.data

import com.google.gson.Gson
import com.vera.core.network.ApiException
import com.vera.core.network.HttpClient
import com.vera.core.network.HttpExecutor
import com.vera.core.network.dto.CreatePaymentRequestDto
import com.vera.core.network.dto.CreatePaymentResponseDto
import com.vera.core.network.dto.CreateSessionRequestDto
import com.vera.core.network.dto.JoinResponseDto
import com.vera.core.network.dto.LinkPaymentRequestDto
import com.vera.core.network.dto.PaymentDto
import com.vera.core.network.dto.SessionListDto
import com.vera.core.network.dto.SessionLicenseDto
import com.vera.core.network.dto.SessionParticipantDto
import com.vera.core.network.dto.SimulateResponseDto
import com.vera.core.network.dto.ViewingSessionDto
import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.PaymentStatus
import com.vera.feature.viewing.domain.SessionLicense
import com.vera.feature.viewing.domain.SessionParticipant
import com.vera.feature.viewing.domain.SessionStatus
import com.vera.feature.viewing.domain.ViewingSession

/**
 * The HTTP implementation of [ViewingRemoteDataSource]. It reuses the shared
 * [HttpClient] and [HttpExecutor], so status handling, response closing and the
 * no-retry policy are identical across features. It holds no token state: the
 * repository supplies the bearer token.
 *
 * The billing calls require an `Idempotency-Key` header, which is passed as an
 * explicit header rather than a body field, mirroring the backend contract.
 */
class HttpViewingRemoteDataSource(
    http: HttpClient,
    private val gson: Gson,
) : ViewingRemoteDataSource {

    private val http = http
    private val executor = HttpExecutor(http, gson)

    override fun listRoomSessions(token: String, roomId: String): List<ViewingSession> {
        val request = http.newRequest(
            path = "/cinema-rooms/$roomId/viewing-sessions",
            method = "GET",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val body = gson.fromJson(text, SessionListDto::class.java)
                ?: throw ApiException.Server(null, "empty session list response")
            body.items.orEmpty().map { it.toDomain() }
        }
    }

    override fun getSession(token: String, sessionId: String): ViewingSession {
        val request = http.newRequest(
            path = "/viewing-sessions/$sessionId",
            method = "GET",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, ViewingSessionDto::class.java)
                ?: throw ApiException.Server(null, "empty session response")
            dto.toDomain()
        }
    }

    override fun createSession(
        token: String,
        roomId: String,
        contentId: String,
        territory: String,
        expectedViewers: Int?,
        expectedDurationSeconds: Int?,
    ): ViewingSession {
        val request = http.newRequest(
            path = "/viewing-sessions",
            method = "POST",
            bearerToken = token,
            jsonBody = gson.toJson(
                CreateSessionRequestDto(
                    roomId = roomId,
                    contentId = contentId,
                    territory = territory,
                    expectedViewers = expectedViewers,
                    expectedDurationSeconds = expectedDurationSeconds,
                ),
            ),
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, ViewingSessionDto::class.java)
                ?: throw ApiException.Server(null, "empty session response")
            dto.toDomain()
        }
    }

    override fun createPayment(
        token: String,
        sessionId: String,
        amountMinor: Long,
        currency: String,
        idempotencyKey: String,
    ): Payment {
        val request = http.newRequest(
            path = "/payments",
            method = "POST",
            bearerToken = token,
            jsonBody = gson.toJson(
                CreatePaymentRequestDto(
                    viewingSessionId = sessionId,
                    amountMinor = amountMinor,
                    currency = currency,
                ),
            ),
            headers = mapOf("Idempotency-Key" to idempotencyKey),
        )
        return executor.execute(request) { text ->
            val body = gson.fromJson(text, CreatePaymentResponseDto::class.java)
                ?: throw ApiException.Server(null, "empty payment response")
            body.payment.toDomain()
        }
    }

    override fun getPayment(token: String, paymentId: String): Payment {
        val request = http.newRequest(
            path = "/payments/$paymentId",
            method = "GET",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, PaymentDto::class.java)
                ?: throw ApiException.Server(null, "empty payment response")
            dto.toDomain()
        }
    }

    override fun simulatePaymentSuccess(token: String, paymentId: String, idempotencyKey: String): Payment {
        val request = http.newRequest(
            path = "/payments/$paymentId/simulate/success",
            method = "POST",
            bearerToken = token,
            headers = mapOf("Idempotency-Key" to idempotencyKey),
        )
        return executor.execute(request) { text ->
            val body = gson.fromJson(text, SimulateResponseDto::class.java)
                ?: throw ApiException.Server(null, "empty simulate response")
            body.payment.toDomain()
        }
    }

    override fun linkPayment(token: String, sessionId: String, paymentId: String): ViewingSession {
        val request = http.newRequest(
            path = "/viewing-sessions/$sessionId/payment",
            method = "POST",
            bearerToken = token,
            jsonBody = gson.toJson(LinkPaymentRequestDto(paymentId = paymentId)),
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, ViewingSessionDto::class.java)
                ?: throw ApiException.Server(null, "empty session response")
            dto.toDomain()
        }
    }

    override fun confirmPayment(token: String, sessionId: String): ViewingSession =
        postSessionAction(token, sessionId, "payment/confirm")

    override fun startSession(token: String, sessionId: String): ViewingSession =
        postSessionAction(token, sessionId, "start")

    override fun endSession(token: String, sessionId: String): ViewingSession =
        postSessionAction(token, sessionId, "end")

    override fun joinSession(token: String, sessionId: String): SessionParticipant {
        val request = http.newRequest(
            path = "/viewing-sessions/$sessionId/participants",
            method = "POST",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, JoinResponseDto::class.java)
                ?: throw ApiException.Server(null, "empty join response")
            dto.participant.toDomain()
        }
    }

    private fun postSessionAction(token: String, sessionId: String, action: String): ViewingSession {
        val request = http.newRequest(
            path = "/viewing-sessions/$sessionId/$action",
            method = "POST",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, ViewingSessionDto::class.java)
                ?: throw ApiException.Server(null, "empty session response")
            dto.toDomain()
        }
    }

    private fun ViewingSessionDto.toDomain() = ViewingSession(
        id = id,
        roomId = roomId,
        contentId = contentId,
        contentType = contentType.orEmpty(),
        episodeId = episodeId,
        organizerId = organizerId,
        status = SessionStatus.fromWire(status),
        territory = territory.orEmpty(),
        paymentId = paymentId,
        license = license?.toDomain(),
        createdAt = createdAt,
        updatedAt = updatedAt,
        participants = participants.orEmpty().map { it.toDomain() },
    )

    private fun SessionLicenseDto.toDomain() = SessionLicense(
        licenseId = licenseId,
        termsVersionId = termsVersionId,
        allowsGroupViewing = allowsGroupViewing,
        maxViewers = maxViewers,
        maxSessionDurationSeconds = maxSessionDurationSeconds,
        territories = territories.orEmpty(),
    )

    private fun SessionParticipantDto.toDomain() = SessionParticipant(
        accountId = accountId,
        role = role.orEmpty(),
        state = state.orEmpty(),
    )

    private fun PaymentDto.toDomain() = Payment(
        id = id,
        payerId = payerId,
        viewingSessionId = viewingSessionId,
        amountMinor = amountMinor,
        currency = currency,
        status = PaymentStatus.fromWire(status),
        paidAt = paidAt,
    )
}
