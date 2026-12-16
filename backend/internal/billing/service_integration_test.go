package billing_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the billing service and the isolated database.
type testEnv struct {
	billing *billing.Service
	db      testdb.Database
}

// newTestEnv creates an isolated schema, applies the real embedded migrations
// and returns a configured billing service.
func newTestEnv(t *testing.T) testEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	return testEnv{
		billing: billing.NewService(db.Pool, billing.Config{}, discardLogger()),
		db:      db,
	}
}

// newAccount inserts an identity account directly and returns its id. Billing
// references the row through a foreign key; the test does not exercise
// identity's own API here.
func newAccount(t *testing.T, env testEnv, email string) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO accounts (email, password_hash) VALUES ($1, 'x') RETURNING id`,
		email,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert account %q: %v", email, err)
	}
	return id
}

const sessionID = "22222222-2222-2222-2222-222222222222"

// createPending creates a payment and fails the test on error.
func createPending(t *testing.T, env testEnv, payerID, key string, amount int64) billing.Payment {
	t.Helper()
	res, err := env.billing.CreatePayment(context.Background(), billing.CreatePaymentParams{
		PayerID:          payerID,
		ViewingSessionID: sessionID,
		AmountMinor:      amount,
		Currency:         "USD",
		IdempotencyKey:   key,
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if res.Replayed {
		t.Fatalf("first CreatePayment unexpectedly replayed")
	}
	return res.Payment
}

// --- 1. Creating a payment --------------------------------------------------------

func TestCreatePayment(t *testing.T) {
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")

	payment := createPending(t, env, payer, "create-1", 599)

	if payment.ID == "" {
		t.Error("payment id is empty")
	}
	if payment.PayerID != payer {
		t.Errorf("payer id = %q, want %q", payment.PayerID, payer)
	}
	if payment.ViewingSessionID != sessionID {
		t.Errorf("session id = %q, want %q", payment.ViewingSessionID, sessionID)
	}
	if payment.AmountMinor != 599 || payment.Currency != "USD" {
		t.Errorf("amount/currency = %d/%q, want 599/USD", payment.AmountMinor, payment.Currency)
	}
	if payment.Status != billing.StatusPending {
		t.Errorf("status = %q, want pending", payment.Status)
	}
	if !payment.UpdatedAt.Equal(payment.CreatedAt) {
		t.Errorf("updated_at %v != created_at %v on a fresh payment", payment.UpdatedAt, payment.CreatedAt)
	}
	if payment.PaidAt != nil {
		t.Error("paid_at set on a pending payment")
	}
}

func TestCreatePaymentNormalizesCurrency(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")

	res, err := env.billing.CreatePayment(ctx, billing.CreatePaymentParams{
		PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 100,
		Currency: " usd ", IdempotencyKey: "k1",
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if res.Payment.Currency != "USD" {
		t.Errorf("currency = %q, want USD", res.Payment.Currency)
	}
}

func TestCreatePaymentRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")

	cases := []struct {
		name string
		p    billing.CreatePaymentParams
	}{
		{"malformed payer", billing.CreatePaymentParams{PayerID: "nope", ViewingSessionID: sessionID, AmountMinor: 100, Currency: "USD", IdempotencyKey: "k"}},
		{"malformed session", billing.CreatePaymentParams{PayerID: payer, ViewingSessionID: "nope", AmountMinor: 100, Currency: "USD", IdempotencyKey: "k"}},
		{"zero amount", billing.CreatePaymentParams{PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 0, Currency: "USD", IdempotencyKey: "k"}},
		{"negative amount", billing.CreatePaymentParams{PayerID: payer, ViewingSessionID: sessionID, AmountMinor: -1, Currency: "USD", IdempotencyKey: "k"}},
		{"bad currency", billing.CreatePaymentParams{PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 100, Currency: "US", IdempotencyKey: "k"}},
		{"non-letters currency", billing.CreatePaymentParams{PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 100, Currency: "U1D", IdempotencyKey: "k"}},
		{"empty key", billing.CreatePaymentParams{PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 100, Currency: "USD", IdempotencyKey: "  "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.billing.CreatePayment(ctx, tc.p); !errors.Is(err, billing.ErrInvalidInput) {
				t.Errorf("error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestCreatePaymentUnknownPayer(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// A well-formed payer id that does not exist: the foreign key rejects it,
	// so no payment is created.
	_, err := env.billing.CreatePayment(ctx, billing.CreatePaymentParams{
		PayerID: "00000000-0000-0000-0000-000000000000", ViewingSessionID: sessionID,
		AmountMinor: 100, Currency: "USD", IdempotencyKey: "k",
	})
	if !errors.Is(err, billing.ErrInvalidInput) {
		t.Errorf("error = %v, want ErrInvalidInput", err)
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM payments`).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if count != 0 {
		t.Errorf("payments = %d, want 0 after a failed create", count)
	}
}

// --- 2. Getting a payment ---------------------------------------------------------

func TestGetPayment(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	created := createPending(t, env, payer, "k", 599)

	got, err := env.billing.GetPayment(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetPayment: %v", err)
	}
	if got.ID != created.ID || got.AmountMinor != 599 {
		t.Errorf("got %+v, want id %q amount 599", got, created.ID)
	}

	if _, err := env.billing.GetPayment(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, billing.ErrNotFound) {
		t.Errorf("unknown payment error = %v, want ErrNotFound", err)
	}
	if _, err := env.billing.GetPayment(ctx, "not-a-uuid"); !errors.Is(err, billing.ErrNotFound) {
		t.Errorf("malformed id error = %v, want ErrNotFound", err)
	}
}

// --- 3. Listing a payer's payments ------------------------------------------------

func TestListPaymentsByPayer(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	other := newAccount(t, env, "other@example.com")

	createPending(t, env, payer, "k1", 100)
	time.Sleep(2 * time.Millisecond)
	createPending(t, env, payer, "k2", 200)
	createPending(t, env, other, "k3", 300)

	payments, page, err := env.billing.ListPaymentsByPayer(ctx, payer, 0, 0)
	if err != nil {
		t.Fatalf("ListPaymentsByPayer: %v", err)
	}
	if len(payments) != 2 {
		t.Fatalf("payments = %d, want 2", len(payments))
	}
	// Newest first.
	if payments[0].AmountMinor != 200 || payments[1].AmountMinor != 100 {
		t.Errorf("order = %d,%d; want 200,100 (newest first)", payments[0].AmountMinor, payments[1].AmountMinor)
	}
	if page.Limit != billing.DefaultPageSize {
		t.Errorf("page limit = %d, want %d", page.Limit, billing.DefaultPageSize)
	}

	// A payer with no payments gets an empty, non-nil slice.
	empty, _, err := env.billing.ListPaymentsByPayer(ctx, "00000000-0000-0000-0000-000000000000", 0, 0)
	if err != nil {
		t.Fatalf("ListPaymentsByPayer empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Errorf("empty list = %v, want non-nil empty slice", empty)
	}
}

func TestListPaymentsByPayerPagination(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	createPending(t, env, payer, "k1", 100)
	createPending(t, env, payer, "k2", 200)
	createPending(t, env, payer, "k3", 300)

	first, _, err := env.billing.ListPaymentsByPayer(ctx, payer, 2, 0)
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	second, _, err := env.billing.ListPaymentsByPayer(ctx, payer, 2, 2)
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(first) != 2 || len(second) != 1 {
		t.Fatalf("page sizes = %d,%d; want 2,1", len(first), len(second))
	}
	if first[0].ID == second[0].ID {
		t.Error("pagination returned overlapping rows")
	}
}

// --- 4. Successful simulation -----------------------------------------------------

func TestSimulateSuccess(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 599)

	res, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: payment.ID, IdempotencyKey: "pay-1",
	})
	if err != nil {
		t.Fatalf("SimulateSuccess: %v", err)
	}
	if res.Replayed {
		t.Error("first SimulateSuccess unexpectedly replayed")
	}
	if res.Payment.Status != billing.StatusPaid {
		t.Errorf("status = %q, want paid", res.Payment.Status)
	}
	if res.Payment.PaidAt == nil {
		t.Error("paid_at not set on success")
	}
	if res.Attempt == nil || res.Attempt.Result != billing.AttemptSucceeded {
		t.Fatalf("attempt = %+v, want a succeeded attempt", res.Attempt)
	}
	if res.Attempt.AttemptNumber != 1 {
		t.Errorf("attempt number = %d, want 1", res.Attempt.AttemptNumber)
	}
}

// --- 5. Failed simulation ---------------------------------------------------------

func TestSimulateFailure(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 599)

	res, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{
		PaymentID: payment.ID, FailureReason: "card declined (simulated)", IdempotencyKey: "fail-1",
	})
	if err != nil {
		t.Fatalf("SimulateFailure: %v", err)
	}
	if res.Payment.Status != billing.StatusFailed {
		t.Errorf("status = %q, want failed", res.Payment.Status)
	}
	if res.Payment.PaidAt != nil {
		t.Error("paid_at set on a failed payment")
	}
	if res.Attempt == nil || res.Attempt.Result != billing.AttemptFailed {
		t.Fatalf("attempt = %+v, want a failed attempt", res.Attempt)
	}
	if res.Attempt.FailureReason == nil || *res.Attempt.FailureReason != "card declined (simulated)" {
		t.Errorf("failure reason = %v, want the supplied reason", res.Attempt.FailureReason)
	}
}

// --- 6. Retry after a failure -----------------------------------------------------

func TestRetryAfterFailure(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 599)

	if _, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{
		PaymentID: payment.ID, IdempotencyKey: "fail-1",
	}); err != nil {
		t.Fatalf("first failure: %v", err)
	}
	// A failed payment can be retried and succeed.
	res, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: payment.ID, IdempotencyKey: "pay-1",
	})
	if err != nil {
		t.Fatalf("retry success: %v", err)
	}
	if res.Payment.Status != billing.StatusPaid {
		t.Errorf("status = %q, want paid after retry", res.Payment.Status)
	}
	if res.Attempt.AttemptNumber != 2 {
		t.Errorf("retry attempt number = %d, want 2", res.Attempt.AttemptNumber)
	}

	attempts, err := env.billing.ListAttempts(ctx, payment.ID)
	if err != nil {
		t.Fatalf("ListAttempts: %v", err)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2 (history preserved)", len(attempts))
	}
	if attempts[0].Result != billing.AttemptFailed || attempts[1].Result != billing.AttemptSucceeded {
		t.Errorf("history = %s,%s; want failed,succeeded", attempts[0].Result, attempts[1].Result)
	}
}

// --- 7. Cancellation --------------------------------------------------------------

func TestCancelPayment(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 599)

	res, err := env.billing.Cancel(ctx, billing.CancelParams{
		PaymentID: payment.ID, IdempotencyKey: "cancel-1",
	})
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if res.Payment.Status != billing.StatusCancelled {
		t.Errorf("status = %q, want cancelled", res.Payment.Status)
	}
	if res.Attempt == nil || res.Attempt.Result != billing.AttemptCancelled {
		t.Fatalf("attempt = %+v, want a cancelled attempt", res.Attempt)
	}
}

// --- 8. Refund --------------------------------------------------------------------

func TestRefundPayment(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 599)

	if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: payment.ID, IdempotencyKey: "pay-1",
	}); err != nil {
		t.Fatalf("success: %v", err)
	}
	res, err := env.billing.Refund(ctx, billing.RefundParams{
		PaymentID: payment.ID, IdempotencyKey: "refund-1",
	})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if res.Payment.Status != billing.StatusRefunded {
		t.Errorf("status = %q, want refunded", res.Payment.Status)
	}
	// paid_at is preserved through the refund.
	if res.Payment.PaidAt == nil {
		t.Error("paid_at lost after refund")
	}
	if res.Attempt == nil || res.Attempt.Result != billing.AttemptRefunded {
		t.Fatalf("attempt = %+v, want a refunded attempt", res.Attempt)
	}
}

// --- 9. Illegal transitions -------------------------------------------------------

func TestIllegalTransitions(t *testing.T) {
	ctx := context.Background()

	t.Run("cannot pay a cancelled payment", func(t *testing.T) {
		env := newTestEnv(t)
		payer := newAccount(t, env, "p@example.com")
		payment := createPending(t, env, payer, "k", 100)
		if _, err := env.billing.Cancel(ctx, billing.CancelParams{PaymentID: payment.ID, IdempotencyKey: "c"}); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "p"}); !errors.Is(err, billing.ErrInvalidTransition) {
			t.Errorf("pay cancelled: error = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("cannot pay twice", func(t *testing.T) {
		env := newTestEnv(t)
		payer := newAccount(t, env, "p@example.com")
		payment := createPending(t, env, payer, "k", 100)
		if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "p1"}); err != nil {
			t.Fatalf("first success: %v", err)
		}
		if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "p2"}); !errors.Is(err, billing.ErrInvalidTransition) {
			t.Errorf("double pay: error = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("cannot refund an unpaid payment", func(t *testing.T) {
		env := newTestEnv(t)
		payer := newAccount(t, env, "p@example.com")
		payment := createPending(t, env, payer, "k", 100)
		if _, err := env.billing.Refund(ctx, billing.RefundParams{PaymentID: payment.ID, IdempotencyKey: "r"}); !errors.Is(err, billing.ErrInvalidTransition) {
			t.Errorf("refund pending: error = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("cannot refund twice", func(t *testing.T) {
		env := newTestEnv(t)
		payer := newAccount(t, env, "p@example.com")
		payment := createPending(t, env, payer, "k", 100)
		if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "p"}); err != nil {
			t.Fatalf("success: %v", err)
		}
		if _, err := env.billing.Refund(ctx, billing.RefundParams{PaymentID: payment.ID, IdempotencyKey: "r1"}); err != nil {
			t.Fatalf("first refund: %v", err)
		}
		if _, err := env.billing.Refund(ctx, billing.RefundParams{PaymentID: payment.ID, IdempotencyKey: "r2"}); !errors.Is(err, billing.ErrInvalidTransition) {
			t.Errorf("double refund: error = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("cannot cancel a paid payment", func(t *testing.T) {
		env := newTestEnv(t)
		payer := newAccount(t, env, "p@example.com")
		payment := createPending(t, env, payer, "k", 100)
		if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "p"}); err != nil {
			t.Fatalf("success: %v", err)
		}
		if _, err := env.billing.Cancel(ctx, billing.CancelParams{PaymentID: payment.ID, IdempotencyKey: "c"}); !errors.Is(err, billing.ErrInvalidTransition) {
			t.Errorf("cancel paid: error = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("cannot fail a paid payment", func(t *testing.T) {
		env := newTestEnv(t)
		payer := newAccount(t, env, "p@example.com")
		payment := createPending(t, env, payer, "k", 100)
		if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "p"}); err != nil {
			t.Fatalf("success: %v", err)
		}
		if _, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{PaymentID: payment.ID, IdempotencyKey: "f"}); !errors.Is(err, billing.ErrInvalidTransition) {
			t.Errorf("fail paid: error = %v, want ErrInvalidTransition", err)
		}
	})
}

func TestIllegalTransitionLeavesNoAttempt(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	// Refunding a still-pending payment is illegal; the rejected operation must
	// append no attempt and must not move the status.
	if _, err := env.billing.Refund(ctx, billing.RefundParams{PaymentID: payment.ID, IdempotencyKey: "x"}); !errors.Is(err, billing.ErrInvalidTransition) {
		t.Fatalf("refund of a pending payment error = %v, want ErrInvalidTransition", err)
	}

	attempts, err := env.billing.ListAttempts(ctx, payment.ID)
	if err != nil {
		t.Fatalf("ListAttempts: %v", err)
	}
	if len(attempts) != 0 {
		t.Fatalf("attempts = %d, want 0 after a rejected transition", len(attempts))
	}

	got, err := env.billing.GetPayment(ctx, payment.ID)
	if err != nil {
		t.Fatalf("GetPayment: %v", err)
	}
	if got.Status != billing.StatusPending {
		t.Errorf("status = %q, want pending (unchanged)", got.Status)
	}
}

// --- 10. Idempotent repeats -------------------------------------------------------

func TestCreatePaymentIdempotentRepeat(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")

	params := billing.CreatePaymentParams{
		PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 599,
		Currency: "USD", IdempotencyKey: "same-key",
	}
	first, err := env.billing.CreatePayment(ctx, params)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	second, err := env.billing.CreatePayment(ctx, params)
	if err != nil {
		t.Fatalf("repeat create: %v", err)
	}
	if !second.Replayed {
		t.Error("repeat create was not reported as a replay")
	}
	if second.Payment.ID != first.Payment.ID {
		t.Errorf("repeat created a different payment: %q vs %q", second.Payment.ID, first.Payment.ID)
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM payments`).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if count != 1 {
		t.Errorf("payments = %d, want 1 (no duplicate from the repeat)", count)
	}
}

func TestTransitionIdempotentRepeat(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	params := billing.SimulateSuccessParams{PaymentID: payment.ID, IdempotencyKey: "pay-key"}
	if _, err := env.billing.SimulateSuccess(ctx, params); err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := env.billing.SimulateSuccess(ctx, params)
	if err != nil {
		t.Fatalf("repeat: %v", err)
	}
	if !second.Replayed {
		t.Error("repeat transition was not reported as a replay")
	}
	if second.Attempt != nil {
		t.Error("a replay must not carry a new attempt")
	}
	if second.Payment.Status != billing.StatusPaid {
		t.Errorf("status = %q, want paid", second.Payment.Status)
	}

	// Exactly one attempt exists: the repeat did not move the status twice.
	attempts, err := env.billing.ListAttempts(ctx, payment.ID)
	if err != nil {
		t.Fatalf("ListAttempts: %v", err)
	}
	if len(attempts) != 1 {
		t.Errorf("attempts = %d, want 1 after a repeat", len(attempts))
	}
}

// --- 11. Idempotency conflict -----------------------------------------------------

func TestCreatePaymentIdempotencyConflict(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")

	key := "conflict-key"
	if _, err := env.billing.CreatePayment(ctx, billing.CreatePaymentParams{
		PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 599, Currency: "USD", IdempotencyKey: key,
	}); err != nil {
		t.Fatalf("first create: %v", err)
	}
	// Same key, different amount: a conflict.
	_, err := env.billing.CreatePayment(ctx, billing.CreatePaymentParams{
		PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 600, Currency: "USD", IdempotencyKey: key,
	})
	if !errors.Is(err, billing.ErrIdempotencyConflict) {
		t.Errorf("conflicting create error = %v, want ErrIdempotencyConflict", err)
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM payments`).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if count != 1 {
		t.Errorf("payments = %d, want 1 (conflict created nothing)", count)
	}
}

func TestTransitionIdempotencyConflict(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	// A failed simulation with a reason, then a re-use of the same key with a
	// different reason: a conflict.
	if _, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{
		PaymentID: payment.ID, FailureReason: "insufficient funds", IdempotencyKey: "f",
	}); err != nil {
		t.Fatalf("first failure: %v", err)
	}
	_, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{
		PaymentID: payment.ID, FailureReason: "different reason", IdempotencyKey: "f",
	})
	if !errors.Is(err, billing.ErrIdempotencyConflict) {
		t.Errorf("conflicting failure error = %v, want ErrIdempotencyConflict", err)
	}
}

// --- 12. Concurrent payment attempts ----------------------------------------------

func TestConcurrentSuccessAttempts(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	const attempts = 8
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		rejected  int
	)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Each goroutine uses a distinct idempotency key, so this is a
			// genuine race to pay the same payment, not a replay.
			_, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
				PaymentID:      payment.ID,
				IdempotencyKey: "pay-" + string(rune('a'+i)),
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, billing.ErrInvalidTransition):
				rejected++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()

	if succeeded != 1 {
		t.Errorf("successful payments = %d, want exactly 1", succeeded)
	}
	if rejected != attempts-1 {
		t.Errorf("rejected attempts = %d, want %d", rejected, attempts-1)
	}

	var succeededAttempts int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM payment_attempts WHERE payment_id = $1 AND result = 'succeeded'`,
		payment.ID,
	).Scan(&succeededAttempts); err != nil {
		t.Fatalf("count succeeded attempts: %v", err)
	}
	if succeededAttempts != 1 {
		t.Errorf("succeeded attempts = %d, want 1", succeededAttempts)
	}
}

func TestConcurrentIdempotentCreate(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")

	params := billing.CreatePaymentParams{
		PayerID: payer, ViewingSessionID: sessionID, AmountMinor: 599,
		Currency: "USD", IdempotencyKey: "race-key",
	}

	const attempts = 8
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		ids   = make(map[string]int)
		fails int
	)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := env.billing.CreatePayment(ctx, params)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				fails++
				return
			}
			ids[res.Payment.ID]++
		}()
	}
	wg.Wait()

	if fails != 0 {
		t.Errorf("concurrent creates failed: %d", fails)
	}
	if len(ids) != 1 {
		t.Errorf("distinct payments = %d, want 1 (idempotent under a race)", len(ids))
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx, `SELECT count(*) FROM payments`).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if count != 1 {
		t.Errorf("payments = %d, want 1", count)
	}
}

// --- 13. Atomicity of Payment and PaymentAttempt ----------------------------------

func TestTransitionAtomicity(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	// A successful transition writes both the status change and the attempt.
	if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: payment.ID, IdempotencyKey: "p",
	}); err != nil {
		t.Fatalf("SimulateSuccess: %v", err)
	}

	var (
		status   string
		attempts int
	)
	if err := env.db.Pool.QueryRow(ctx, `SELECT status FROM payments WHERE id = $1`, payment.ID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM payment_attempts WHERE payment_id = $1`, payment.ID).Scan(&attempts); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if status != "paid" || attempts != 1 {
		t.Errorf("status=%q attempts=%d, want paid/1 (payment and attempt written together)", status, attempts)
	}

	// A rejected transition writes neither. The DB also refuses a direct
	// illegal status change, proving the guard holds even outside the Service.
	tx, err := env.db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE payments SET status = 'pending' WHERE id = $1`, payment.ID); err == nil {
		t.Error("database allowed an illegal paid -> pending transition")
	}
}

// --- 14. Database integrity constraints -------------------------------------------

func TestDatabaseIntegrityConstraints(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	t.Run("amount must be positive", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx,
			`INSERT INTO payments (payer_id, viewing_session_id, amount_minor, currency)
			 VALUES ($1, $2, 0, 'USD')`, payer, sessionID)
		if err == nil {
			t.Error("database accepted a non-positive amount")
		}
	})

	t.Run("currency shape enforced", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx,
			`INSERT INTO payments (payer_id, viewing_session_id, amount_minor, currency)
			 VALUES ($1, $2, 100, 'usd')`, payer, sessionID)
		if err == nil {
			t.Error("database accepted a lower-case currency")
		}
	})

	t.Run("unknown payer rejected by the foreign key", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx,
			`INSERT INTO payments (payer_id, viewing_session_id, amount_minor, currency)
			 VALUES ('00000000-0000-0000-0000-000000000000', $1, 100, 'USD')`, sessionID)
		if err == nil {
			t.Error("database accepted a payment for an unknown payer")
		}
	})

	t.Run("attempt numbers unique within a payment", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx,
			`INSERT INTO payment_attempts (payment_id, attempt_number, result) VALUES ($1, 1, 'failed')`, payment.ID)
		if err != nil {
			t.Fatalf("insert first attempt: %v", err)
		}
		_, err = env.db.Pool.Exec(ctx,
			`INSERT INTO payment_attempts (payment_id, attempt_number, result) VALUES ($1, 1, 'failed')`, payment.ID)
		if err == nil {
			t.Error("database accepted a duplicate attempt number")
		}
	})

	t.Run("attempts are immutable", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx,
			`UPDATE payment_attempts SET result = 'succeeded' WHERE payment_id = $1`, payment.ID)
		if err == nil {
			t.Error("database allowed editing a payment attempt")
		}
	})

	t.Run("attempts cannot be deleted directly", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx,
			`DELETE FROM payment_attempts WHERE payment_id = $1`, payment.ID)
		if err == nil {
			t.Error("database allowed deleting a payment attempt")
		}
	})

	t.Run("payer deletion restricted while a payment exists", func(t *testing.T) {
		_, err := env.db.Pool.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, payer)
		if err == nil {
			t.Error("database allowed deleting a payer with a payment")
		}
	})
}

func TestDeletingPaymentCascadesAttemptsAndIdempotency(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)
	if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: payment.ID, IdempotencyKey: "p",
	}); err != nil {
		t.Fatalf("SimulateSuccess: %v", err)
	}

	if _, err := env.db.Pool.Exec(ctx, `DELETE FROM payments WHERE id = $1`, payment.ID); err != nil {
		t.Fatalf("delete payment: %v", err)
	}

	var attempts, idem int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM payment_attempts WHERE payment_id = $1`, payment.ID).Scan(&attempts); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM payment_idempotency WHERE payment_id = $1`, payment.ID).Scan(&idem); err != nil {
		t.Fatalf("count idempotency: %v", err)
	}
	if attempts != 0 || idem != 0 {
		t.Errorf("after cascade: attempts=%d idempotency=%d, want 0 and 0", attempts, idem)
	}
}

// --- 15. Attempt history preserved ------------------------------------------------

func TestAttemptHistoryPreserved(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	payer := newAccount(t, env, "payer@example.com")
	payment := createPending(t, env, payer, "k", 100)

	// fail -> fail -> success -> refund: four attempts, in order.
	if _, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{
		PaymentID: payment.ID, FailureReason: "first", IdempotencyKey: "f1",
	}); err != nil {
		t.Fatalf("failure 1: %v", err)
	}
	if _, err := env.billing.SimulateFailure(ctx, billing.SimulateFailureParams{
		PaymentID: payment.ID, FailureReason: "second", IdempotencyKey: "f2",
	}); err != nil {
		t.Fatalf("failure 2: %v", err)
	}
	if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: payment.ID, IdempotencyKey: "p",
	}); err != nil {
		t.Fatalf("success: %v", err)
	}
	if _, err := env.billing.Refund(ctx, billing.RefundParams{
		PaymentID: payment.ID, IdempotencyKey: "r",
	}); err != nil {
		t.Fatalf("refund: %v", err)
	}

	attempts, err := env.billing.ListAttempts(ctx, payment.ID)
	if err != nil {
		t.Fatalf("ListAttempts: %v", err)
	}
	want := []billing.AttemptResult{
		billing.AttemptFailed, billing.AttemptFailed,
		billing.AttemptSucceeded, billing.AttemptRefunded,
	}
	if len(attempts) != len(want) {
		t.Fatalf("attempts = %d, want %d", len(attempts), len(want))
	}
	for i, a := range attempts {
		if a.Result != want[i] {
			t.Errorf("attempt %d result = %q, want %q", i, a.Result, want[i])
		}
		if a.AttemptNumber != i+1 {
			t.Errorf("attempt %d number = %d, want %d", i, a.AttemptNumber, i+1)
		}
	}

	if _, err := env.billing.ListAttempts(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, billing.ErrNotFound) {
		t.Errorf("attempts of unknown payment error = %v, want ErrNotFound", err)
	}
}

// TestAllMigrationsApply asserts all nine migrations were applied in order; it
// also proves the billing migration coexists with the earlier modules.
func TestAllMigrationsApply(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	rows, err := env.db.Pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	defer rows.Close()

	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate versions: %v", err)
	}
	// The expected count is derived from the embedded migrations, so adding a
	// migration never leaves this assertion stale. Verifying it is non-zero also
	// proves the embed actually carries the files.
	want := migrations.Count()
	if want == 0 {
		t.Fatal("no embedded migrations found")
	}
	if len(versions) != want {
		t.Fatalf("applied migrations = %d (%v), want %d", len(versions), versions, want)
	}
	for i, v := range versions {
		if v != int64(i+1) {
			t.Errorf("version[%d] = %d, want %d", i, v, i+1)
		}
	}
}
