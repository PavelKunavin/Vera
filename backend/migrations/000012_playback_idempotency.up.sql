-- 000012_playback_idempotency.up.sql
--
-- Full-result idempotency records for playback commands.
--
-- Playback commands (play, pause, seek) already carry an expected revision and
-- are refused on a stale one, but that alone cannot make a *retry after a lost
-- response* safe: if another command advanced the revision in between, the
-- retry would be a conflict rather than the original result. This table stores,
-- for one logical command, the exact result it produced, so a retried command
-- returns the original result instead of re-running or conflicting.
--
-- Ownership: the viewing module owns this table. A record belongs to one
-- session (ON DELETE CASCADE) and one operation kind, identified by a
-- caller-supplied idempotency key. The key is only meaningful within a
-- (session, scope) pair, so the same key used in another session or for another
-- command kind never collides, while reusing a key with different parameters in
-- the same scope is detected as a conflict by comparing request_hash.
--
-- Why store the full result rather than a reference: a playback state row is
-- mutated in place by later commands, so re-reading it would return the
-- *current* state, not the state the original command produced. The result is
-- therefore captured here at command time, in the same transaction that applied
-- it, so a committed command and its replayable result can never be split.
--
-- The existing revision check is unchanged and still governs commands that
-- carry no idempotency key; this table only adds a stronger guarantee for the
-- commands that do.

CREATE TABLE viewing_playback_idempotency (
    -- The session the command ran in. Deleting a session removes its
    -- idempotency records; they have no meaning on their own.
    session_id           uuid        NOT NULL REFERENCES viewing_sessions (id) ON DELETE CASCADE,

    -- The command kind: a key is only meaningful within the operation it was
    -- used for, so a play key does not collide with a seek key.
    scope                text        NOT NULL,

    -- The opaque, caller-supplied idempotency key. Its length bound matches the
    -- service's validation so storage and application agree.
    key                  text        NOT NULL,

    -- A hash of the command's identifying parameters (the expected revision,
    -- and the target position for a seek). Reusing a key with different
    -- parameters is a conflict, detected by comparing this value.
    request_hash         text        NOT NULL,

    -- The full result the command produced, captured at command time. It is
    -- self-contained: nothing here changes when the playback state changes.
    result_status        text        NOT NULL,
    result_position_ms   bigint      NOT NULL,
    result_updated_at    timestamptz NOT NULL,
    result_revision      bigint      NOT NULL,
    result_controller_id uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,
    result_created_at    timestamptz NOT NULL,

    created_at           timestamptz NOT NULL DEFAULT now(),

    -- The primary key makes a key unique within a (session, scope), and its
    -- leading session_id column serves the ON DELETE CASCADE from sessions.
    PRIMARY KEY (session_id, scope, key),

    CONSTRAINT viewing_playback_idempotency_scope_valid
        CHECK (scope IN ('play', 'pause', 'seek')),
    CONSTRAINT viewing_playback_idempotency_key_length
        CHECK (char_length(key) BETWEEN 1 AND 200),
    CONSTRAINT viewing_playback_idempotency_result_status_valid
        CHECK (result_status IN ('paused', 'playing')),
    CONSTRAINT viewing_playback_idempotency_result_position_nonneg
        CHECK (result_position_ms >= 0)
);
