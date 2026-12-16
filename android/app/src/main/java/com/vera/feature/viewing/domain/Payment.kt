package com.vera.feature.viewing.domain

/**
 * The state of a simulated payment, as defined by the backend `billing` module.
 * The simulator never moves real money and stores no card data. [Unknown] exists
 * only so an unrecognised future state does not crash parsing.
 */
enum class PaymentStatus(val wire: String) {
    /** Created; no outcome recorded yet. */
    Pending("pending"),

    /** A successful simulated payment; the session may be confirmed. */
    Paid("paid"),

    /** A declined simulated payment. */
    Failed("failed"),

    /** A cancelled simulated payment. */
    Cancelled("cancelled"),

    /** A refunded simulated payment. */
    Refunded("refunded"),

    /** An unrecognised state. */
    Unknown("");

    /** True once a successful payment was recorded. */
    val isPaid: Boolean get() = this == Paid

    companion object {
        fun fromWire(value: String?): PaymentStatus =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/**
 * A simulated payment for a viewing session. Exactly one payment belongs to a
 * session, and only the session's organiser may create it.
 */
data class Payment(
    val id: String,
    val payerId: String,
    val viewingSessionId: String,
    val amountMinor: Long,
    val currency: String,
    val status: PaymentStatus,
    val paidAt: String?,
)
