-- 000002_identity.up.sql
--
-- Identity module tables: accounts and authentication sessions.
--
-- The identity module owns these tables. Other modules must not read or write
-- them directly; they go through the identity module's public interface.

CREATE TABLE accounts (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    email         text        NOT NULL,
    password_hash text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- Email uniqueness is case-insensitive. The application normalises email to
-- lower case before writing, and this index enforces uniqueness regardless,
-- so a race or a future code path cannot create two accounts for the same
-- address in different cases.
CREATE UNIQUE INDEX accounts_email_lower_key ON accounts (lower(email));

CREATE TABLE sessions (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id   uuid        NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    token_hash   text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_used_at timestamptz NOT NULL DEFAULT now(),
    revoked_at   timestamptz
);

-- The raw session token is never stored; only its SHA-256 hash is kept here.
CREATE UNIQUE INDEX sessions_token_hash_key ON sessions (token_hash);

-- Supports finding a user's active sessions.
CREATE INDEX sessions_account_active_idx ON sessions (account_id) WHERE revoked_at IS NULL;

-- Supports future cleanup of expired sessions.
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);
