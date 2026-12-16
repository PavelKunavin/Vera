-- 000011_playback.up.sql
--
-- Server-authoritative playback state for a viewing session.
--
-- A viewing session is a jointly-watched running of one catalog entry; its
-- playback state (paused/playing, a position and a monotonic revision) is
-- owned by the session. 000007 deliberately left the session itself free of
-- playback fields; this migration adds them as a separate, mutable row that is
-- strictly 1:1 with a session.
--
-- Why a separate table rather than columns on viewing_sessions:
--   * the session row is governed by a strict immutability guard (identity,
--     content selection and the captured licence snapshot never change). Adding
--     frequently-written playback columns there would mean widening that guard
--     and mixing two different lifecycles in one row;
--   * playback state exists only once a session has actually become active, so
--     pending/ready sessions have no playback row at all;
--   * the realtime/transport layer already treats "session:<id>" as the topic,
--     so playback is naturally a per-session, not per-room, resource.
--
-- Semantics:
--   * status is 'paused' or 'playing'. For 'playing', position_ms is the
--     position at updated_at; the position at any later server instant is
--     position_ms + (instant - updated_at), never negative. For 'paused',
--     position_ms is the frozen position.
--   * revision is a monotonically increasing version of this state. A client
--     supplies the revision it expects; a mismatch is a conflict, not an
--     overwrite, so a stale or replayed command can never silently jump the
--     session backwards.
--   * controller_id is the account allowed to issue playback commands. It is a
--     distinct role from the organiser and the payer; for this first version it
--     is initialised to the organiser, but it is stored explicitly so the rule
--     is not conflated with the organiser role and can be changed later without
--     a schema change. Automatic handover is deliberately not implemented.
--   * updated_at is the server time anchor. It is always assigned by the
--     database clock, never by a client.

CREATE TABLE viewing_playback_states (
    -- One playback state per session. Deleting a session removes its playback
    -- state; the state cannot exist on its own.
    session_id      uuid        PRIMARY KEY REFERENCES viewing_sessions (id) ON DELETE CASCADE,

    status          text        NOT NULL DEFAULT 'paused',
    position_ms     bigint      NOT NULL DEFAULT 0,

    -- The server-side time anchor for position_ms when status = 'playing'.
    updated_at      timestamptz NOT NULL DEFAULT now(),

    -- Monotonic version of this state. It only ever increases.
    revision        bigint      NOT NULL DEFAULT 0,

    -- The account allowed to control playback. Explicit and distinct from the
    -- organiser and the payer.
    controller_id   uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,

    created_at      timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT viewing_playback_states_status_valid
        CHECK (status IN ('paused', 'playing')),
    CONSTRAINT viewing_playback_states_position_nonneg
        CHECK (position_ms >= 0),
    CONSTRAINT viewing_playback_states_revision_nonneg
        CHECK (revision >= 0)
);

-- The guard makes the storage itself enforce the two invariants the application
-- relies on: a playback row never changes session, and its revision never moves
-- backwards. A bug that would otherwise replay a revision is refused here.
CREATE FUNCTION viewing_playback_states_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.session_id IS DISTINCT FROM OLD.session_id THEN
        RAISE EXCEPTION 'playback state % session cannot be changed', OLD.session_id
            USING ERRCODE = 'check_violation';
    END IF;

    IF NEW.revision <= OLD.revision THEN
        RAISE EXCEPTION 'playback state % revision must increase (% -> %)',
            OLD.session_id, OLD.revision, NEW.revision
            USING ERRCODE = 'check_violation';
    END IF;

    RETURN NEW;
END;
$$;

CREATE TRIGGER viewing_playback_states_guard
    BEFORE UPDATE ON viewing_playback_states
    FOR EACH ROW EXECUTE FUNCTION viewing_playback_states_guard();

-- Playback state is not deleted on its own; the only allowed deletion is the
-- cascade that removes a session. By then the parent row is already gone, so
-- the lookup finds nothing and the cascade proceeds.
CREATE FUNCTION viewing_playback_states_delete_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM viewing_sessions WHERE id = OLD.session_id) THEN
        RAISE EXCEPTION 'playback state % cannot be deleted', OLD.session_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER viewing_playback_states_delete_guard
    BEFORE DELETE ON viewing_playback_states
    FOR EACH ROW EXECUTE FUNCTION viewing_playback_states_delete_guard();

-- Backfill a playback row for every session that had already started before
-- this migration, so a pre-existing active (or ended) session has a state like
-- any other. The controller is the session's organiser, matching the rule new
-- sessions get when they become active. The state is paused at position zero:
-- no playback command was ever recorded, so there is nothing to reconstruct.
INSERT INTO viewing_playback_states (session_id, status, position_ms, updated_at, revision, controller_id)
SELECT id, 'paused', 0, COALESCE(started_at, now()), 0, organizer_id
FROM viewing_sessions
WHERE status IN ('active', 'ended');
