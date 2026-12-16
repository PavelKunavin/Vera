package billing

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Service implements the billing use cases: creating a simulated payment,
// reading payments and their attempt history, and the simulated state changes
// (success, failure, cancellation and refund). It is a payment simulator: it
// contacts no provider and records only the product's own decisions.
//
// The payer of a payment is supplied by the caller from trusted internal
// context; this module never derives it from an untrusted public field. All
// writing operations are idempotent through a caller-supplied key, and each
// state change is stored atomically together with its attempt row.
type Service struct {
	store           *store
	logger          *slog.Logger
	defaultPageSize int
	maxPageSize     int
}

// NewService builds the billing service on top of the given pool. Zero Config
// fields fall back to the documented defaults.
func NewService(pool *pgxpool.Pool, cfg Config, logger *slog.Logger) *Service {
	if cfg.DefaultPageSize <= 0 {
		cfg.DefaultPageSize = DefaultPageSize
	}
	if cfg.MaxPageSize <= 0 {
		cfg.MaxPageSize = MaxPageSize
	}
	if cfg.DefaultPageSize > cfg.MaxPageSize {
		cfg.DefaultPageSize = cfg.MaxPageSize
	}
	return &Service{
		store:           newStore(pool),
		logger:          logger,
		defaultPageSize: cfg.DefaultPageSize,
		maxPageSize:     cfg.MaxPageSize,
	}
}

// resolvePage validates a requested limit/offset pair and fills in the default
// page size. A limit of zero means "use the default"; a negative limit or
// offset, or a limit above the maximum, is ErrInvalidInput.
func (s *Service) resolvePage(limit, offset int) (Page, error) {
	if offset < 0 || limit < 0 {
		return Page{}, ErrInvalidInput
	}
	if limit == 0 {
		limit = s.defaultPageSize
	}
	if limit > s.maxPageSize {
		return Page{}, ErrInvalidInput
	}
	return Page{Limit: limit, Offset: offset}, nil
}

// CreatePayment creates a new simulated payment in the pending status. The
// payer id and the intended session id must be well-formed UUIDs, the amount
// must be positive and the currency a three-letter code. Creation is
// idempotent: repeating the call with the same key and parameters returns the
// original payment with Replayed set, while reusing the key with different
// parameters returns ErrIdempotencyConflict. An unknown payer is
// ErrInvalidInput.
func (s *Service) CreatePayment(ctx context.Context, p CreatePaymentParams) (CreatePaymentResult, error) {
	if !isUUID(p.PayerID) || !isUUID(p.ViewingSessionID) {
		return CreatePaymentResult{}, ErrInvalidInput
	}
	if p.AmountMinor <= 0 {
		return CreatePaymentResult{}, ErrInvalidInput
	}
	currency := normalizeCurrency(p.Currency)
	if !validCurrency(currency) {
		return CreatePaymentResult{}, ErrInvalidInput
	}
	key, err := validateIdempotencyKey(p.IdempotencyKey)
	if err != nil {
		return CreatePaymentResult{}, err
	}

	normalized := CreatePaymentParams{
		PayerID:          p.PayerID,
		ViewingSessionID: p.ViewingSessionID,
		AmountMinor:      p.AmountMinor,
		Currency:         currency,
		IdempotencyKey:   key,
	}
	// The hash covers the identifying parameters of the operation, so a reused
	// key with different parameters is detected as a conflict. It is over the
	// normalised values, so a retry that differs only in case or whitespace
	// still matches.
	requestHash := canonicalRequestHash(normalized)

	payment, replayed, err := s.store.createPayment(ctx, normalized, requestHash)
	if err != nil {
		return CreatePaymentResult{}, s.mapError(err)
	}
	return CreatePaymentResult{Payment: payment, Replayed: replayed}, nil
}

// GetPayment returns a payment by id, or ErrNotFound.
func (s *Service) GetPayment(ctx context.Context, id string) (Payment, error) {
	if !isUUID(id) {
		return Payment{}, ErrNotFound
	}
	payment, err := s.store.getPayment(ctx, id)
	if err != nil {
		return Payment{}, s.mapError(err)
	}
	return payment, nil
}

// ListPaymentsByPayer returns one page of a payer's payments, newest first. The
// payer id is trusted internal context, not an untrusted field. An empty result
// is a non-nil empty slice.
func (s *Service) ListPaymentsByPayer(ctx context.Context, payerID string, limit, offset int) ([]Payment, Page, error) {
	if !isUUID(payerID) {
		return nil, Page{}, ErrInvalidInput
	}
	page, err := s.resolvePage(limit, offset)
	if err != nil {
		return nil, Page{}, err
	}
	payments, err := s.store.listPaymentsByPayer(ctx, payerID, page.Limit, page.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	if payments == nil {
		payments = []Payment{}
	}
	return payments, page, nil
}

// ListAttempts returns the attempt history of a payment in order. A missing
// payment is ErrNotFound; a payment with no attempts yields a non-nil empty
// slice. The full history is always returned: attempts are never rewritten or
// removed.
func (s *Service) ListAttempts(ctx context.Context, paymentID string) ([]PaymentAttempt, error) {
	if !isUUID(paymentID) {
		return nil, ErrNotFound
	}
	// Confirm the payment exists, so "no such payment" and "no attempts" are
	// distinguishable.
	if _, err := s.store.getPayment(ctx, paymentID); err != nil {
		return nil, s.mapError(err)
	}
	attempts, err := s.store.listAttempts(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if attempts == nil {
		attempts = []PaymentAttempt{}
	}
	return attempts, nil
}

// SimulateSuccess records a successful simulated payment. The payment moves to
// paid and a succeeded attempt is appended. Paying an already-paid or refunded
// payment, or a cancelled one, is ErrInvalidTransition; re-running the same
// operation with the same key is an idempotent replay.
func (s *Service) SimulateSuccess(ctx context.Context, p SimulateSuccessParams) (SimulateResult, error) {
	return s.transition(ctx, p.PaymentID, p.IdempotencyKey, attemptSucceeded, "")
}

// SimulateFailure records a declined simulated payment. The payment moves to
// failed and a failed attempt is appended, carrying the optional non-secret
// reason. A pending or previously failed payment may fail; a paid, refunded or
// cancelled one may not (ErrInvalidTransition).
func (s *Service) SimulateFailure(ctx context.Context, p SimulateFailureParams) (SimulateResult, error) {
	return s.transition(ctx, p.PaymentID, p.IdempotencyKey, attemptFailed, p.FailureReason)
}

// Cancel cancels a payment. A pending or failed payment may be cancelled and
// moves to cancelled; a paid, refunded or already cancelled payment may not
// (ErrInvalidTransition).
func (s *Service) Cancel(ctx context.Context, p CancelParams) (SimulateResult, error) {
	return s.transition(ctx, p.PaymentID, p.IdempotencyKey, attemptCancelled, "")
}

// Refund records a simulated refund. Only a paid payment may be refunded
// (ErrInvalidTransition otherwise); it moves to refunded. A second refund is
// rejected, since a refunded payment is no longer paid.
func (s *Service) Refund(ctx context.Context, p RefundParams) (SimulateResult, error) {
	return s.transition(ctx, p.PaymentID, p.IdempotencyKey, attemptRefunded, "")
}

// transition validates common inputs and dispatches a state-changing simulated
// operation.
func (s *Service) transition(ctx context.Context, paymentID, key string, kind attemptKind, reason string) (SimulateResult, error) {
	if !isUUID(paymentID) {
		return SimulateResult{}, ErrNotFound
	}
	validatedKey, err := validateIdempotencyKey(key)
	if err != nil {
		return SimulateResult{}, err
	}

	spec := transitionSpec{
		scope:       kind.scope,
		requestHash: canonicalRequestHash(transitionRequest{PaymentID: paymentID, Kind: kind.result}),
		result:      kind.result,
		newStatus:   kind.newStatus,
		setPaidAt:   kind.result == AttemptSucceeded,
		allowed:     kind.allowed,
	}
	if kind.result == AttemptFailed {
		normalizedReason, err := normalizeFailureReason(reason)
		if err != nil {
			return SimulateResult{}, err
		}
		spec.failureReason = normalizedReason
		// The reason is part of the operation's identity: the same key with a
		// different reason is a conflict, not a silent replay.
		spec.requestHash = canonicalRequestHash(transitionRequest{
			PaymentID: paymentID, Kind: kind.result, FailureReason: normalizedReason,
		})
	}

	result, err := s.store.applyTransition(ctx, paymentID, validatedKey, spec)
	if err != nil {
		return SimulateResult{}, s.mapError(err)
	}
	return result, nil
}

// attemptKind bundles the fixed properties of a simulated operation.
type attemptKind struct {
	scope     string
	result    AttemptResult
	newStatus Status
	allowed   func(current Status) bool
}

var (
	attemptSucceeded = attemptKind{
		scope:     scopePay,
		result:    AttemptSucceeded,
		newStatus: StatusPaid,
		allowed:   func(c Status) bool { return c == StatusPending || c == StatusFailed },
	}
	attemptFailed = attemptKind{
		scope:     scopeFail,
		result:    AttemptFailed,
		newStatus: StatusFailed,
		allowed:   func(c Status) bool { return c == StatusPending || c == StatusFailed },
	}
	attemptCancelled = attemptKind{
		scope:     scopeCancel,
		result:    AttemptCancelled,
		newStatus: StatusCancelled,
		allowed:   func(c Status) bool { return c == StatusPending || c == StatusFailed },
	}
	attemptRefunded = attemptKind{
		scope:     scopeRefund,
		result:    AttemptRefunded,
		newStatus: StatusRefunded,
		allowed:   func(c Status) bool { return c == StatusPaid },
	}
)

// transitionRequest is the hashed identity of a state-changing operation. Only
// the fields that distinguish one logical operation from another are included,
// so an exact replay matches while a re-used key with different parameters does
// not.
type transitionRequest struct {
	PaymentID     string
	Kind          AttemptResult
	FailureReason *string
}

// mapError translates internal store errors into the public sentinel errors. It
// also converts any check violation not already handled into ErrInvalidTransition,
// since billing's check constraints all encode business rules (illegal
// transition, immutable field, immutable attempt).
func (s *Service) mapError(err error) error {
	switch {
	case err == nil:
		return nil
	case isNotFound(err) || errors.Is(err, errRowNotFound):
		return ErrNotFound
	case errors.Is(err, errInvalidTransition) || isCheckViolation(err):
		return ErrInvalidTransition
	case errors.Is(err, errIdempotencyClash):
		return ErrIdempotencyConflict
	case errors.Is(err, errUnknownPayer):
		return ErrInvalidInput
	case errors.Is(err, errIdempotencyMissing):
		// An idempotency record was expected but gone: an internal
		// inconsistency, not a caller error. Surface it as a conflict so the
		// caller does not silently proceed.
		return ErrIdempotencyConflict
	default:
		return err
	}
}
