-- 000006_billing.up.sql
--
-- Billing module tables: simulated session payments, the history of payment
-- attempts and the idempotency records that make the writing operations safe to
-- retry.
--
-- IMPORTANT: Billing is a payment *simulator*. No real money moves, no payment
-- provider is contacted, and no card data, CVV, bank credentials or real
-- payment tokens are accepted or stored anywhere. A payment here records what
-- the product logic decided (a session was paid for, refunded, and so on) so
-- the rest of Vera can be built and tested. Replacing the simulator with a real
-- provider is a later, separate concern.
--
-- The billing module owns these tables. It references identity's accounts table
-- through a foreign key only, for the payer, and never writes to identity
-- tables. It does not reference a viewing_sessions table: the viewing module
-- does not exist yet, so viewing_session_id is a plain uuid that records the
-- session a payment is intended for. It is NOT a verified foreign key today.
-- When the viewing module lands, a real FK (and a validation that the session
-- exists and belongs to the payer) will be added by a later migration; until
-- then no code should treat the value as a checked reference.
--
-- As with licensing, the billing module is not wired to the HTTP API: there are
-- no public endpoints and no cross-module calls.

-- A payer account cannot be deleted while payments reference it. Financial
-- history must not silently disappear, so ON DELETE RESTRICT is used rather
-- than CASCADE: deleting an account with payments is refused until the
-- payments are explicitly dealt with.
CREATE TABLE payments (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- The payer, from identity. Supplied by trusted internal context, never by
    -- an untrusted client field.
    payer_id           uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,
    -- The viewing session this payment is for. A plain uuid for now: the
    -- viewing module does not exist yet, so this is deliberately NOT a foreign
    -- key (see the header comment).
    viewing_session_id uuid        NOT NULL,
    -- Amount in the minor unit of the currency (for example cents). Integer
    -- only: floating point is never used for money.
    amount_minor       bigint      NOT NULL,
    -- ISO 4217 currency code, upper case.
    currency           text        NOT NULL,
    -- Lifecycle status. Transitions are constrained by the guard trigger below.
    status             text        NOT NULL DEFAULT 'pending',
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    -- Set when the simulated payment succeeded; remains set after a refund, so
    -- the fact that the session was once paid for is preserved.
    paid_at            timestamptz,

    CONSTRAINT payments_amount_positive
        CHECK (amount_minor > 0),
    CONSTRAINT payments_currency_valid
        CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT payments_status_valid
        CHECK (status IN ('pending', 'paid', 'failed', 'cancelled', 'refunded')),

    -- paid_at only exists once the payment has actually been paid. A pending,
    -- failed or cancelled payment must never claim a payment timestamp.
    CONSTRAINT payments_paid_at_consistency
        CHECK (paid_at IS NULL OR status IN ('paid', 'refunded'))
);

-- Supports listing a payer's payments, newest first.
CREATE INDEX payments_payer_idx ON payments (payer_id, created_at DESC, id DESC);

-- Supports finding the payments of a viewing session.
CREATE INDEX payments_session_idx ON payments (viewing_session_id);

-- Supports filtering and future reconciliation by status.
CREATE INDEX payments_status_idx ON payments (status);

-- The history of simulated payment attempts. Each row records one attempt and
-- its outcome. Rows are append-only: existing results are never rewritten, so
-- the full history is always available.
CREATE TABLE payment_attempts (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id     uuid        NOT NULL REFERENCES payments (id) ON DELETE CASCADE,
    -- Attempt number, unique within the payment. Assigned by the service as
    -- max(attempt_number) + 1 under a row lock; the unique constraint is the
    -- safety net against a race.
    attempt_number integer     NOT NULL,
    -- Outcome of the attempt. 'succeeded' is a successful simulated payment,
    -- 'failed' a declined one, 'cancelled' a cancellation and 'refunded' a
    -- simulated refund.
    result         text        NOT NULL,
    -- Reason for a failed attempt. Only meaningful when result = 'failed', and
    -- deliberately a free-form, caller-supplied, non-secret string: it never
    -- carries card data or provider details.
    failure_reason text,
    created_at     timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT payment_attempts_number_positive
        CHECK (attempt_number > 0),
    CONSTRAINT payment_attempts_result_valid
        CHECK (result IN ('succeeded', 'failed', 'cancelled', 'refunded')),
    CONSTRAINT payment_attempts_reason_only_on_failure
        CHECK (failure_reason IS NULL OR result = 'failed'),

    -- An attempt number is unique within its payment.
    CONSTRAINT payment_attempts_number_key UNIQUE (payment_id, attempt_number)
);

-- Supports loading a payment's attempts in order.
CREATE INDEX payment_attempts_payment_idx ON payment_attempts (payment_id, attempt_number);

-- Idempotency records for billing's writing operations. A (scope, key) pair
-- identifies one logical operation; the row remembers which payment it
-- produced and a hash of its parameters. Repeating the operation with the same
-- key returns the same payment; reusing the key with different parameters is a
-- conflict. Storing this in the database (rather than in process memory) means
-- idempotency survives a restart and holds across concurrent processes.
--
-- scope distinguishes the kind of operation (payment creation, a simulated
-- success/failure, cancellation, refund), so a key is only meaningful within
-- its operation kind.
CREATE TABLE payment_idempotency (
    scope        text        NOT NULL,
    key          text        NOT NULL,
    request_hash text        NOT NULL,
    payment_id   uuid        NOT NULL REFERENCES payments (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),

    PRIMARY KEY (scope, key),

    CONSTRAINT payment_idempotency_scope_valid
        CHECK (scope IN ('create', 'pay', 'fail', 'cancel', 'refund')),
    CONSTRAINT payment_idempotency_key_length
        CHECK (char_length(key) BETWEEN 1 AND 200)
);

-- Supports cleaning up a payment's idempotency records with it (the FK cascade
-- needs the index for an efficient delete).
CREATE INDEX payment_idempotency_payment_idx ON payment_idempotency (payment_id);

-- The payments guard enforces two rules the application must not be able to
-- violate even by a bug or a manual statement:
--
--   * the identity and money fields of a payment never change after creation
--     (who paid, for which session, how much and in what currency);
--   * the status only moves along the allowed transitions:
--       pending -> paid | failed | cancelled
--       failed  -> paid | failed | cancelled   (a retry after a failure)
--       paid    -> refunded
--
-- Any other transition is rejected at the storage layer. updated_at is bumped
-- here so it always reflects the last change. The same-status case is allowed:
-- it is how a failed payment records another failed attempt.
CREATE FUNCTION payments_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.payer_id IS DISTINCT FROM OLD.payer_id
       OR NEW.viewing_session_id IS DISTINCT FROM OLD.viewing_session_id
       OR NEW.amount_minor IS DISTINCT FROM OLD.amount_minor
       OR NEW.currency IS DISTINCT FROM OLD.currency
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'payment % immutable fields cannot be modified', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    IF NEW.status IS DISTINCT FROM OLD.status THEN
        IF NOT (
            (OLD.status = 'pending' AND NEW.status IN ('paid', 'failed', 'cancelled'))
            OR (OLD.status = 'failed' AND NEW.status IN ('paid', 'failed', 'cancelled'))
            OR (OLD.status = 'paid' AND NEW.status = 'refunded')
        ) THEN
            RAISE EXCEPTION 'illegal payment status transition % -> %', OLD.status, NEW.status
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;

    NEW.updated_at := now();
    RETURN NEW;
END;
$$;

CREATE TRIGGER payments_guard
    BEFORE UPDATE ON payments
    FOR EACH ROW EXECUTE FUNCTION payments_guard();

-- Payment attempts are append-only: an existing attempt is never modified, so
-- its recorded outcome is preserved.
CREATE FUNCTION payment_attempts_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'payment attempt % is immutable', OLD.id
        USING ERRCODE = 'check_violation';
END;
$$;

CREATE TRIGGER payment_attempts_immutable
    BEFORE UPDATE ON payment_attempts
    FOR EACH ROW EXECUTE FUNCTION payment_attempts_immutable();

-- Attempts cannot be deleted on their own either, which would rewrite history
-- just as much as editing them. The one allowed deletion is the cascade that
-- removes a payment: by the time the child rows are deleted the parent row is
-- already gone, so the lookup below finds nothing and the cascade proceeds.
CREATE FUNCTION payment_attempts_delete_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM payments WHERE id = OLD.payment_id) THEN
        RAISE EXCEPTION 'payment attempt % cannot be deleted', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER payment_attempts_delete_guard
    BEFORE DELETE ON payment_attempts
    FOR EACH ROW EXECUTE FUNCTION payment_attempts_delete_guard();
