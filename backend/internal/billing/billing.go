// Package billing implements the Vera billing module: the accounting and
// simulation of the payment for a shared viewing session.
//
// IMPORTANT: this is a payment *simulator*, not a payment system. No real money
// moves, no payment provider is contacted, and no card numbers, CVV/CVC codes,
// bank credentials or real payment tokens are accepted or stored. The module
// records what the product logic decided — a session was paid for, declined,
// cancelled or refunded — so the rest of Vera can be built and tested. Swapping
// the simulator for a real provider is a later, separate concern.
//
// The module owns the payments, payment_attempts and payment_idempotency
// tables. It references identity's accounts table through a foreign key only,
// for the payer, and never writes to identity tables. It deliberately does not
// reference a viewing_sessions table: the viewing module does not exist yet, so
// a payment stores the intended session id as a plain uuid. That value is NOT a
// verified reference today; a real foreign key and a check that the session
// exists and belongs to the payer will be added when the viewing module lands.
//
// What this module deliberately does not do: create a ViewingSession, check
// licenses, grant playback permission, manage session participants, sync
// playback, contact a payment provider, handle webhooks, pay rights holders,
// share revenue, compute fees or taxes, expose public HTTP endpoints, or
// activate licenses. Payment, ViewingSession, CinemaRoom and License stay
// separate entities.
package billing

import (
	"errors"
	"time"
)

// Status is the lifecycle status of a payment. Transitions between statuses are
// constrained (see the Service and the database guard): a payment only follows
// the allowed paths, so a cancelled payment cannot be paid and a refunded
// payment cannot be paid again.
type Status string

const (
	// StatusPending is a payment that has been created but not yet resolved.
	StatusPending Status = "pending"

	// StatusPaid is a payment for which a successful simulated payment was
	// recorded.
	StatusPaid Status = "paid"

	// StatusFailed is a payment whose simulated payment was declined. It may
	// still be retried.
	StatusFailed Status = "failed"

	// StatusCancelled is a payment that was cancelled and cannot be paid.
	StatusCancelled Status = "cancelled"

	// StatusRefunded is a payment that was paid and then refunded.
	StatusRefunded Status = "refunded"
)

// Valid reports whether s is a known payment status.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusPaid, StatusFailed, StatusCancelled, StatusRefunded:
		return true
	default:
		return false
	}
}

// AttemptResult is the outcome recorded for one simulated payment attempt. The
// names mirror the payment statuses: a successful attempt moves a payment to
// paid, and so on.
type AttemptResult string

const (
	// AttemptSucceeded is a successful simulated payment.
	AttemptSucceeded AttemptResult = "succeeded"

	// AttemptFailed is a declined simulated payment.
	AttemptFailed AttemptResult = "failed"

	// AttemptCancelled is a cancellation.
	AttemptCancelled AttemptResult = "cancelled"

	// AttemptRefunded is a simulated refund.
	AttemptRefunded AttemptResult = "refunded"
)

// Valid reports whether r is a known attempt result.
func (r AttemptResult) Valid() bool {
	switch r {
	case AttemptSucceeded, AttemptFailed, AttemptCancelled, AttemptRefunded:
		return true
	default:
		return false
	}
}

// Sentinel errors returned by the Service. They describe caller mistakes or
// expected business outcomes; the availability of a payment is a normal result,
// not an error.
var (
	// ErrNotFound is returned when a payment does not exist.
	ErrNotFound = errors.New("billing: not found")

	// ErrInvalidInput is returned when a caller supplies an invalid argument,
	// such as a malformed identifier, a non-positive amount, a bad currency
	// code or an unknown payer.
	ErrInvalidInput = errors.New("billing: invalid input")

	// ErrInvalidTransition is returned when an operation would move a payment
	// through a transition the state machine forbids, such as paying a
	// cancelled payment or refunding one that was never paid.
	ErrInvalidTransition = errors.New("billing: invalid status transition")

	// ErrIdempotencyConflict is returned when an idempotency key is reused with
	// different parameters than the original operation.
	ErrIdempotencyConflict = errors.New("billing: idempotency key reused with different parameters")
)

// Internal errors used to translate storage results. They are wrapped, never
// returned to callers and never leak.
var (
	errRowNotFound        = errors.New("billing: row not found")
	errInvalidTransition  = errors.New("billing: invalid transition")
	errIdempotencyClash   = errors.New("billing: idempotency conflict")
	errIdempotencyMissing = errors.New("billing: idempotency record missing")
	errUnknownPayer       = errors.New("billing: unknown payer")
)

// Payment is a simulated payment for one viewing session, made by one payer.
// Its identity and money fields are immutable after creation; only the status
// (and the derived timestamps) change over its life.
type Payment struct {
	ID               string
	PayerID          string
	ViewingSessionID string
	// AmountMinor is the amount in the minor unit of the currency (for
	// example cents). Money is always an integer; floating point is never
	// used.
	AmountMinor int64
	// Currency is an ISO 4217 code, upper case (for example "USD").
	Currency  string
	Status    Status
	CreatedAt time.Time
	UpdatedAt time.Time
	// PaidAt is set when the simulated payment succeeded and remains set after
	// a refund, so the fact that the session was once paid for is preserved.
	PaidAt *time.Time
}

// PaymentAttempt is one recorded simulated attempt for a payment. Attempts are
// append-only: an existing attempt is never modified, so the history is
// preserved.
type PaymentAttempt struct {
	ID            string
	PaymentID     string
	AttemptNumber int
	Result        AttemptResult
	// FailureReason explains a declined attempt. It is only set for a failed
	// attempt, is caller-supplied and must never contain secrets or card data.
	FailureReason *string
	CreatedAt     time.Time
}

// CreatePaymentParams describes a new simulated payment. The payer id is
// supplied by trusted internal context, never parsed from an untrusted public
// request by this module.
type CreatePaymentParams struct {
	// PayerID is the paying account from identity.
	PayerID string

	// ViewingSessionID is the viewing session the payment is for. It is not
	// validated to exist yet (the viewing module does not exist).
	ViewingSessionID string

	// AmountMinor is the price in the minor unit of Currency, set by the
	// trusted calling code. Billing does not hard-code a product price.
	AmountMinor int64

	// Currency is the ISO 4217 code of the amount.
	Currency string

	// IdempotencyKey makes the creation safe to retry. A repeated call with
	// the same key returns the same payment; reusing the key with different
	// parameters is a conflict.
	IdempotencyKey string
}

// SimulateSuccessParams records a successful simulated payment.
type SimulateSuccessParams struct {
	PaymentID      string
	IdempotencyKey string
}

// SimulateFailureParams records a declined simulated payment.
type SimulateFailureParams struct {
	PaymentID string
	// FailureReason is an optional, non-secret explanation of the decline.
	FailureReason  string
	IdempotencyKey string
}

// CancelParams cancels a payment.
type CancelParams struct {
	PaymentID      string
	IdempotencyKey string
}

// RefundParams records a simulated refund of a paid payment.
type RefundParams struct {
	PaymentID      string
	IdempotencyKey string
}

// CreatePaymentResult is the result of creating a payment. Replayed is true
// when the call matched an existing idempotency record and returned the
// original payment instead of creating a new one.
type CreatePaymentResult struct {
	Payment  Payment
	Replayed bool
}

// SimulateResult is the result of a state-changing simulated operation. Attempt
// is the attempt that was appended, or nil when the call was a replay of an
// earlier operation (Replayed is true), in which case no new attempt exists.
type SimulateResult struct {
	Payment  Payment
	Attempt  *PaymentAttempt
	Replayed bool
}

// Config holds the tunable billing settings. Zero values fall back to defaults
// in NewService.
type Config struct {
	// DefaultPageSize is the page size used when listing omits the limit.
	DefaultPageSize int

	// MaxPageSize is the largest page size a single listing may ask for.
	MaxPageSize int
}

// Defaults applied when a Config field is left at its zero value.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// Page is a resolved, validated page request.
type Page struct {
	Limit  int
	Offset int
}
