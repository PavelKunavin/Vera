package com.vera.feature.viewing.domain

/**
 * The lifecycle state of a viewing session, as defined by the backend `viewing`
 * module. [Unknown] exists only so an unrecognised future state does not crash
 * parsing; the UI must treat it as "not running".
 */
enum class SessionStatus(val wire: String) {
    /** Created; waiting for its payment to be confirmed. */
    PendingPayment("pending_payment"),

    /** Payment confirmed; may be started by the organiser. */
    Ready("ready"),

    /** Currently running; the room's film selection is frozen. */
    Active("active"),

    /** Finished normally. */
    Ended("ended"),

    /** Cancelled by the organiser. */
    Cancelled("cancelled"),

    /** Expired without starting in time. */
    Expired("expired"),

    /** An unrecognised state. */
    Unknown("");

    /** True only while the session is running. */
    val isActive: Boolean get() = this == Active

    /** True while the session still occupies the room and blocks a re-selection. */
    val isOpen: Boolean
        get() = this == PendingPayment || this == Ready || this == Active

    companion object {
        fun fromWire(value: String?): SessionStatus =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/**
 * The stored licence snapshot a session runs under, so a client can display the
 * conditions (viewer limit, duration limit, territories) without re-querying the
 * licensing module. It never carries a playback URL or token.
 */
data class SessionLicense(
    val licenseId: String,
    val termsVersionId: String,
    val allowsGroupViewing: Boolean,
    val maxViewers: Int,
    val maxSessionDurationSeconds: Int,
    val territories: List<String>,
)

/** A participant of a viewing session. */
data class SessionParticipant(
    val accountId: String,
    val role: String,
    val state: String,
)

/**
 * A viewing session. It is a single, time-bounded viewing of one piece of
 * content inside a cinema room, owned by the organiser who pays for it. The
 * organiser is the only account that may link a payment, confirm it, start and
 * end the session.
 */
data class ViewingSession(
    val id: String,
    val roomId: String,
    val contentId: String,
    val contentType: String,
    val episodeId: String?,
    val organizerId: String,
    val status: SessionStatus,
    val territory: String,
    val paymentId: String?,
    val license: SessionLicense?,
    val createdAt: String?,
    val updatedAt: String?,
    val participants: List<SessionParticipant>,
)
