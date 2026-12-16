package com.vera.core.network.dto

import com.google.gson.annotations.SerializedName

/**
 * Wire DTOs for the backend viewing and billing (payment simulator) APIs. They
 * mirror the exact JSON the Go backend sends (see backend/README.md,
 * viewing/httpapi and billing/httpapi). This is the only place that knows the
 * wire field names; the domain models are mapped in the remote data source.
 */

/** The stored licence snapshot a session runs under. */
data class SessionLicenseDto(
    @SerializedName("licenseId") val licenseId: String,
    @SerializedName("termsVersionId") val termsVersionId: String,
    @SerializedName("version") val version: Int = 0,
    @SerializedName("allowsGroupViewing") val allowsGroupViewing: Boolean = false,
    @SerializedName("maxViewers") val maxViewers: Int = 0,
    @SerializedName("maxSessionDurationSeconds") val maxSessionDurationSeconds: Int = 0,
    @SerializedName("validFrom") val validFrom: String? = null,
    @SerializedName("validUntil") val validUntil: String? = null,
    @SerializedName("territories") val territories: List<String>? = null,
    @SerializedName("effectiveAt") val effectiveAt: String? = null,
)

/** A participant of a viewing session. */
data class SessionParticipantDto(
    @SerializedName("accountId") val accountId: String,
    @SerializedName("role") val role: String? = null,
    @SerializedName("state") val state: String? = null,
    @SerializedName("joinedAt") val joinedAt: String? = null,
    @SerializedName("leftAt") val leftAt: String? = null,
)

/**
 * A viewing session, as returned by every viewing endpoint. It carries no
 * playback URL or token; those come from the separate playback endpoint.
 * [participants] is present only in the session-details responses (create,
 * get), not in the single-session responses (link, confirm, start, end,
 * cancel).
 */
data class ViewingSessionDto(
    @SerializedName("id") val id: String,
    @SerializedName("roomId") val roomId: String,
    @SerializedName("contentId") val contentId: String,
    @SerializedName("contentType") val contentType: String? = null,
    @SerializedName("episodeId") val episodeId: String? = null,
    @SerializedName("organizerId") val organizerId: String,
    @SerializedName("status") val status: String,
    @SerializedName("territory") val territory: String? = null,
    @SerializedName("paymentId") val paymentId: String? = null,
    @SerializedName("license") val license: SessionLicenseDto? = null,
    @SerializedName("createdAt") val createdAt: String? = null,
    @SerializedName("updatedAt") val updatedAt: String? = null,
    @SerializedName("startedAt") val startedAt: String? = null,
    @SerializedName("watchDeadline") val watchDeadline: String? = null,
    @SerializedName("endedAt") val endedAt: String? = null,
    @SerializedName("cancelledAt") val cancelledAt: String? = null,
    @SerializedName("expiredAt") val expiredAt: String? = null,
    @SerializedName("participants") val participants: List<SessionParticipantDto>? = null,
)

/** Response of GET /cinema-rooms/{id}/viewing-sessions. */
data class SessionListDto(
    @SerializedName("items") val items: List<ViewingSessionDto>? = null,
    @SerializedName("limit") val limit: Int = 0,
    @SerializedName("offset") val offset: Int = 0,
)

/**
 * Response of POST /viewing-sessions/{id}/participants:
 * `{"participant":{...},"joined":bool}`. "joined" is false when the caller was
 * already an active participant.
 */
data class JoinResponseDto(
    @SerializedName("participant") val participant: SessionParticipantDto,
    @SerializedName("joined") val joined: Boolean = false,
)

/** Request body of POST /viewing-sessions. */
data class CreateSessionRequestDto(
    @SerializedName("roomId") val roomId: String,
    @SerializedName("contentId") val contentId: String,
    @SerializedName("episodeId") val episodeId: String? = null,
    @SerializedName("territory") val territory: String,
    @SerializedName("expectedViewers") val expectedViewers: Int? = null,
    @SerializedName("expectedDurationSeconds") val expectedDurationSeconds: Int? = null,
)

/** Request body of POST /viewing-sessions/{id}/payment. */
data class LinkPaymentRequestDto(
    @SerializedName("paymentId") val paymentId: String,
)

/** A payment, as returned by the billing simulator. */
data class PaymentDto(
    @SerializedName("id") val id: String,
    @SerializedName("payerId") val payerId: String,
    @SerializedName("viewingSessionId") val viewingSessionId: String,
    @SerializedName("amountMinor") val amountMinor: Long,
    @SerializedName("currency") val currency: String,
    @SerializedName("status") val status: String,
    @SerializedName("createdAt") val createdAt: String? = null,
    @SerializedName("updatedAt") val updatedAt: String? = null,
    @SerializedName("paidAt") val paidAt: String? = null,
)

/** Response of POST /payments: `{"payment":{...},"replayed":bool}`. */
data class CreatePaymentResponseDto(
    @SerializedName("payment") val payment: PaymentDto,
    @SerializedName("replayed") val replayed: Boolean = false,
)

/** A single recorded payment attempt. */
data class PaymentAttemptDto(
    @SerializedName("id") val id: String,
    @SerializedName("paymentId") val paymentId: String,
    @SerializedName("attemptNumber") val attemptNumber: Int = 0,
    @SerializedName("result") val result: String,
    @SerializedName("failureReason") val failureReason: String? = null,
    @SerializedName("createdAt") val createdAt: String? = null,
)

/** Response of the payment simulate endpoints (success/failure/cancel/refund). */
data class SimulateResponseDto(
    @SerializedName("payment") val payment: PaymentDto,
    @SerializedName("attempt") val attempt: PaymentAttemptDto? = null,
    @SerializedName("replayed") val replayed: Boolean = false,
)

/** Response of GET /payments/{id}/attempts. */
data class PaymentAttemptsDto(
    @SerializedName("attempts") val attempts: List<PaymentAttemptDto>? = null,
)

/** Request body of POST /payments. */
data class CreatePaymentRequestDto(
    @SerializedName("viewingSessionId") val viewingSessionId: String,
    @SerializedName("amountMinor") val amountMinor: Long,
    @SerializedName("currency") val currency: String,
)

/**
 * The server-authoritative playback state, returned by GET
 * /viewing-sessions/{id}/playback and by each playback command. [serverTime] is
 * the authoritative server clock, and [expectedPositionMs] is the position the
 * state implies at that instant, so a client synchronises without trusting the
 * device clock.
 */
data class PlaybackDto(
    @SerializedName("sessionId") val sessionId: String,
    @SerializedName("status") val status: String,
    @SerializedName("positionMs") val positionMs: Long,
    @SerializedName("updatedAt") val updatedAt: String? = null,
    @SerializedName("serverTime") val serverTime: String? = null,
    @SerializedName("expectedPositionMs") val expectedPositionMs: Long = 0,
    @SerializedName("revision") val revision: Long = 0,
    @SerializedName("controllerId") val controllerId: String? = null,
)

/** Request body of the play/pause commands: just the expected revision. */
data class PlaybackCommandRequestDto(
    @SerializedName("expectedRevision") val expectedRevision: Long,
)

/** Request body of the seek command: the expected revision and the target position. */
data class SeekRequestDto(
    @SerializedName("expectedRevision") val expectedRevision: Long,
    @SerializedName("positionMs") val positionMs: Long,
)
