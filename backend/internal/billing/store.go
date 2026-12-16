package billing

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store holds the SQL queries owned by the billing module. It is unexported so
// that other modules cannot bypass the Service and reach the tables directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// Idempotency scopes. A key is only meaningful within the operation kind it was
// used for, so a key used to create a payment does not collide with the same
// key used to refund one.
const (
	scopeCreate = "create"
	scopePay    = "pay"
	scopeFail   = "fail"
	scopeCancel = "cancel"
	scopeRefund = "refund"
)

// paymentColumns is the column list shared by the payment queries, kept in one
// place so scanning stays in sync.
const paymentColumns = `id, payer_id, viewing_session_id, amount_minor, currency,
    status, created_at, updated_at, paid_at`

// scanPayment reads one payment row in the order of paymentColumns.
func scanPayment(row pgx.Row) (Payment, error) {
	var (
		p  Payment
		st string
	)
	if err := row.Scan(
		&p.ID, &p.PayerID, &p.ViewingSessionID, &p.AmountMinor, &p.Currency,
		&st, &p.CreatedAt, &p.UpdatedAt, &p.PaidAt,
	); err != nil {
		return Payment{}, err
	}
	p.Status = Status(st)
	return p, nil
}

// createPayment inserts a payment together with its idempotency record in one
// transaction, so a payment is never created without the record that makes the
// creation replayable. When the idempotency key already exists the transaction
// is rolled back (leaving no payment behind) and the existing record is
// consulted: a matching request replays the original payment, a different one
// is a conflict. An unknown payer fails the foreign key and yields
// errUnknownPayer.
func (s *store) createPayment(ctx context.Context, p CreatePaymentParams, requestHash string) (Payment, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Payment{}, false, fmt.Errorf("begin create payment transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const insertQ = `
INSERT INTO payments (payer_id, viewing_session_id, amount_minor, currency, status)
VALUES ($1, $2, $3, $4, 'pending')
RETURNING ` + paymentColumns

	payment, err := scanPayment(tx.QueryRow(ctx, insertQ,
		p.PayerID, p.ViewingSessionID, p.AmountMinor, p.Currency,
	))
	if err != nil {
		if isForeignKeyViolation(err) {
			return Payment{}, false, errUnknownPayer
		}
		return Payment{}, false, fmt.Errorf("insert payment: %w", err)
	}

	if err := insertIdempotency(ctx, tx, scopeCreate, p.IdempotencyKey, requestHash, payment.ID); err != nil {
		if isUniqueViolation(err) {
			// The key is already used. Discard our payment and resolve
			// against the existing record.
			_ = tx.Rollback(ctx)
			return s.replayCreate(ctx, p.IdempotencyKey, requestHash)
		}
		return Payment{}, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Payment{}, false, fmt.Errorf("commit create payment transaction: %w", err)
	}
	return payment, false, nil
}

// replayCreate resolves a create call whose idempotency key already exists. A
// matching request hash returns the original payment; anything else is a
// conflict.
func (s *store) replayCreate(ctx context.Context, key, requestHash string) (Payment, bool, error) {
	rec, err := s.readIdempotency(ctx, scopeCreate, key)
	if err != nil {
		return Payment{}, false, err
	}
	if rec.RequestHash != requestHash {
		return Payment{}, false, errIdempotencyClash
	}
	payment, err := s.getPayment(ctx, rec.PaymentID)
	if err != nil {
		return Payment{}, false, err
	}
	return payment, true, nil
}

// getPayment returns a payment by id, or errRowNotFound.
func (s *store) getPayment(ctx context.Context, id string) (Payment, error) {
	const q = `SELECT ` + paymentColumns + ` FROM payments WHERE id = $1`

	payment, err := scanPayment(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, errRowNotFound
	}
	if err != nil {
		return Payment{}, fmt.Errorf("get payment: %w", err)
	}
	return payment, nil
}

// listPaymentsByPayer returns one page of a payer's payments, newest first. The
// order is stable so pagination never skips or repeats rows.
func (s *store) listPaymentsByPayer(ctx context.Context, payerID string, limit, offset int) ([]Payment, error) {
	const q = `
SELECT ` + paymentColumns + `
FROM payments
WHERE payer_id = $1
ORDER BY created_at DESC, id DESC
LIMIT $2 OFFSET $3`

	rows, err := s.pool.Query(ctx, q, payerID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list payments: %w", err)
	}
	defer rows.Close()

	var out []Payment
	for rows.Next() {
		p, err := scanPayment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan payment: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list payments: %w", err)
	}
	return out, nil
}

// listAttempts returns a payment's attempts in order, preserving the full
// history.
func (s *store) listAttempts(ctx context.Context, paymentID string) ([]PaymentAttempt, error) {
	const q = `
SELECT id, payment_id, attempt_number, result, failure_reason, created_at
FROM payment_attempts
WHERE payment_id = $1
ORDER BY attempt_number`

	rows, err := s.pool.Query(ctx, q, paymentID)
	if err != nil {
		return nil, fmt.Errorf("list attempts: %w", err)
	}
	defer rows.Close()

	var out []PaymentAttempt
	for rows.Next() {
		var (
			a   PaymentAttempt
			res string
		)
		if err := rows.Scan(&a.ID, &a.PaymentID, &a.AttemptNumber, &res, &a.FailureReason, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan attempt: %w", err)
		}
		a.Result = AttemptResult(res)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list attempts: %w", err)
	}
	return out, nil
}

// transitionSpec describes one state-changing simulated operation.
type transitionSpec struct {
	scope         string
	requestHash   string
	result        AttemptResult
	failureReason *string
	// allowed reports whether the transition is legal from the current status.
	allowed func(current Status) bool
	// newStatus is the status the payment moves to.
	newStatus Status
	// setPaidAt records the simulated payment timestamp (success only).
	setPaidAt bool
}

// applyTransition performs one state-changing operation atomically: it locks the
// payment, resolves idempotency, validates the transition, appends the attempt
// and moves the payment status — all in one transaction, so a payment change
// and its attempt row are never split. The database guard is the safety net if
// the validation is ever bypassed.
func (s *store) applyTransition(ctx context.Context, paymentID, key string, spec transitionSpec) (SimulateResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SimulateResult{}, fmt.Errorf("begin transition transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the payment row for the whole operation. Concurrent operations on
	// the same payment serialise here, which also serialises attempt-number
	// assignment.
	const lockQ = `SELECT ` + paymentColumns + ` FROM payments WHERE id = $1 FOR UPDATE`
	current, err := scanPayment(tx.QueryRow(ctx, lockQ, paymentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SimulateResult{}, errRowNotFound
	}
	if err != nil {
		return SimulateResult{}, fmt.Errorf("lock payment: %w", err)
	}

	// Idempotency first: a replay must not append a second attempt or move the
	// status twice.
	rec, found, err := readIdempotencyTx(ctx, tx, spec.scope, key)
	if err != nil {
		return SimulateResult{}, err
	}
	if found {
		if rec.RequestHash == spec.requestHash && rec.PaymentID == paymentID {
			// Exact replay: return the current state without changes.
			return SimulateResult{Payment: current, Replayed: true}, nil
		}
		return SimulateResult{}, errIdempotencyClash
	}

	if !spec.allowed(current.Status) {
		return SimulateResult{}, errInvalidTransition
	}

	// Next attempt number, computed under the payment row lock.
	const nextQ = `SELECT coalesce(max(attempt_number), 0) + 1 FROM payment_attempts WHERE payment_id = $1`
	var nextNumber int
	if err := tx.QueryRow(ctx, nextQ, paymentID).Scan(&nextNumber); err != nil {
		return SimulateResult{}, fmt.Errorf("next attempt number: %w", err)
	}

	// Move the payment. The guard triggers set updated_at and, on failure,
	// reject an illegal transition too.
	updated, err := updatePaymentStatus(ctx, tx, paymentID, spec.newStatus, spec.setPaidAt)
	if err != nil {
		return SimulateResult{}, err
	}

	attempt, err := insertAttempt(ctx, tx, paymentID, nextNumber, spec.result, spec.failureReason)
	if err != nil {
		return SimulateResult{}, err
	}

	if err := insertIdempotency(ctx, tx, spec.scope, key, spec.requestHash, paymentID); err != nil {
		if isUniqueViolation(err) {
			// A concurrent operation with the same key won the race (possible
			// only across different payments, since same-payment operations
			// already serialise on the row lock). Discard our work and
			// resolve against the existing record.
			_ = tx.Rollback(ctx)
			return s.resolveTransitionReplay(ctx, paymentID, key, spec)
		}
		return SimulateResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return SimulateResult{}, fmt.Errorf("commit transition transaction: %w", err)
	}
	return SimulateResult{Payment: updated, Attempt: &attempt}, nil
}

// resolveTransitionReplay handles the rare race where two concurrent operations
// share an idempotency key across different payments. It re-reads the existing
// record and either replays it or reports a conflict.
func (s *store) resolveTransitionReplay(ctx context.Context, paymentID, key string, spec transitionSpec) (SimulateResult, error) {
	rec, err := s.readIdempotency(ctx, spec.scope, key)
	if err != nil {
		return SimulateResult{}, err
	}
	if rec.RequestHash != spec.requestHash || rec.PaymentID != paymentID {
		return SimulateResult{}, errIdempotencyClash
	}
	payment, err := s.getPayment(ctx, rec.PaymentID)
	if err != nil {
		return SimulateResult{}, err
	}
	return SimulateResult{Payment: payment, Replayed: true}, nil
}

// updatePaymentStatus moves a payment to newStatus, optionally stamping paid_at,
// and returns the updated row. The row is already locked and the transition was
// validated under that lock, so this is the actual move; the database guard
// remains the safety net and turns any transition it rejects into
// errInvalidTransition.
func updatePaymentStatus(ctx context.Context, tx pgx.Tx, paymentID string, newStatus Status, setPaidAt bool) (Payment, error) {
	const q = `
UPDATE payments
SET status = $2,
    paid_at = CASE WHEN $3 THEN now() ELSE paid_at END,
    updated_at = now()
WHERE id = $1
RETURNING ` + paymentColumns

	payment, err := scanPayment(tx.QueryRow(ctx, q, paymentID, string(newStatus), setPaidAt))
	if errors.Is(err, pgx.ErrNoRows) {
		// The row exists (it is locked), so no rows means the guard rejected
		// the transition… except an UPDATE rejected by a trigger raises an
		// error instead. NoRows here would mean the row vanished, which the
		// lock prevents; treat it as a not-found for safety.
		return Payment{}, errRowNotFound
	}
	if err != nil {
		if isCheckViolation(err) {
			return Payment{}, errInvalidTransition
		}
		return Payment{}, fmt.Errorf("update payment status: %w", err)
	}
	return payment, nil
}

// insertAttempt appends one attempt row.
func insertAttempt(ctx context.Context, tx pgx.Tx, paymentID string, number int, result AttemptResult, reason *string) (PaymentAttempt, error) {
	const q = `
INSERT INTO payment_attempts (payment_id, attempt_number, result, failure_reason)
VALUES ($1, $2, $3, $4)
RETURNING id, payment_id, attempt_number, result, failure_reason, created_at`

	var (
		a   PaymentAttempt
		res string
	)
	err := tx.QueryRow(ctx, q, paymentID, number, string(result), reason).
		Scan(&a.ID, &a.PaymentID, &a.AttemptNumber, &res, &a.FailureReason, &a.CreatedAt)
	if err != nil {
		return PaymentAttempt{}, fmt.Errorf("insert attempt: %w", err)
	}
	a.Result = AttemptResult(res)
	return a, nil
}

// idempotencyRecord is a stored idempotency entry.
type idempotencyRecord struct {
	RequestHash string
	PaymentID   string
}

// insertIdempotency writes an idempotency record. A duplicate (scope, key)
// raises a unique violation, which the caller resolves.
func insertIdempotency(ctx context.Context, tx pgx.Tx, scope, key, requestHash, paymentID string) error {
	const q = `
INSERT INTO payment_idempotency (scope, key, request_hash, payment_id)
VALUES ($1, $2, $3, $4)`
	if _, err := tx.Exec(ctx, q, scope, key, requestHash, paymentID); err != nil {
		return err
	}
	return nil
}

// readIdempotencyTx reads an idempotency record inside a transaction.
func readIdempotencyTx(ctx context.Context, tx pgx.Tx, scope, key string) (idempotencyRecord, bool, error) {
	const q = `SELECT request_hash, payment_id FROM payment_idempotency WHERE scope = $1 AND key = $2`

	var rec idempotencyRecord
	err := tx.QueryRow(ctx, q, scope, key).Scan(&rec.RequestHash, &rec.PaymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return idempotencyRecord{}, false, nil
	}
	if err != nil {
		return idempotencyRecord{}, false, fmt.Errorf("read idempotency: %w", err)
	}
	return rec, true, nil
}

// readIdempotency reads an idempotency record on its own. It expects the record
// to exist (it is called after a unique violation confirmed one), so a missing
// row is an internal inconsistency.
func (s *store) readIdempotency(ctx context.Context, scope, key string) (idempotencyRecord, error) {
	const q = `SELECT request_hash, payment_id FROM payment_idempotency WHERE scope = $1 AND key = $2`

	var rec idempotencyRecord
	err := s.pool.QueryRow(ctx, q, scope, key).Scan(&rec.RequestHash, &rec.PaymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return idempotencyRecord{}, errIdempotencyMissing
	}
	if err != nil {
		return idempotencyRecord{}, fmt.Errorf("read idempotency: %w", err)
	}
	return rec, nil
}
