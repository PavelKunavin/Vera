-- 000007_viewing.up.sql
--
-- Viewing module tables: shared viewing sessions and their participants.
--
-- A viewing session is a concrete, jointly-watched running of one catalog
-- entry inside one cinema room: who organises it, which content it is about,
-- the licence conditions captured when it was created, whether it has been
-- paid for, and the state of its lifecycle. It is deliberately NOT a playback
-- or streaming record: realtime transport, chat and playback synchronisation
-- are separate, later modules.
--
-- Ownership: the viewing module owns these two tables. It references identity's
-- accounts table through foreign keys for the organiser and the participants
-- (never writing to identity tables). References to a cinema room, a catalog
-- entry and a billing payment are stored as plain uuids and are NOT foreign
-- keys: those modules own their tables, and a session is validated against
-- their public interfaces at the moment it is created or a payment is linked.
-- This mirrors how billing keeps a plain viewing_session_id today.
--
-- The licence conditions that governed a session at creation are embedded in
-- the session row itself (license_id, terms_version_id, version, group-viewing
-- flag, viewer limit, maximum duration, validity window and territories). The
-- row is immutable in those columns, so a later change to the licence can never
-- silently change an existing session.

-- A viewing session. Its identity, content selection and captured licence
-- snapshot are immutable after creation; only its lifecycle state, its linked
-- payment and the derived timestamps change over its life (see the guard
-- trigger below).
CREATE TABLE viewing_sessions (
    id                            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),

    -- The cinema room this session happens in. Owned by the cinemaroom module;
    -- a plain uuid here, checked against cinemaroom's public interface.
    room_id                       uuid        NOT NULL,
    -- The catalog entry the session is about. Owned by the catalog module; a
    -- plain uuid here, checked against catalog's public interface.
    content_id                    uuid        NOT NULL,
    -- The kind of the referenced entry, captured so a session's content is
    -- unambiguous without re-reading the catalog on every request.
    content_type                  text        NOT NULL,
    -- An optional concrete episode, only for a series. It is validated to
    -- belong to content_id when the session is created. NULL means the session
    -- is about the catalog entry itself (a whole series or a movie).
    episode_id                    uuid,

    -- The organiser. A role separate from the cinema room owner: the organiser
    -- is an account that must be a member of the room. It is not assumed to be
    -- the room owner.
    organizer_id                  uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,

    -- Lifecycle state. Legal transitions are enforced by the guard trigger.
    status                        text        NOT NULL DEFAULT 'pending_payment',

    -- The territory the availability check was evaluated for. The session runs
    -- under the licence snapshot captured for this territory.
    territory                     text        NOT NULL,

    -- The linked billing payment, if any. Owned by the billing module; a plain
    -- uuid here. It may be set once and is never changed afterwards. For the
    -- first version the payer is expected to be the organiser, but that is a
    -- service-level check, not a stored invariant, so it can change later.
    payment_id                    uuid,

    -- Captured licence snapshot (see the header). Immutable after creation.
    license_id                    uuid        NOT NULL,
    terms_version_id              uuid        NOT NULL,
    terms_version                 integer     NOT NULL,
    allows_group_viewing          boolean     NOT NULL,
    max_viewers                   integer     NOT NULL,
    max_session_duration_seconds  integer     NOT NULL,
    license_valid_from            timestamptz NOT NULL,
    license_valid_until           timestamptz,
    license_territories           text[]      NOT NULL,
    snapshot_effective_at         timestamptz NOT NULL,

    created_at                    timestamptz NOT NULL DEFAULT now(),
    updated_at                    timestamptz NOT NULL DEFAULT now(),
    started_at                    timestamptz,
    ended_at                      timestamptz,
    cancelled_at                  timestamptz,
    expired_at                    timestamptz,

    CONSTRAINT viewing_sessions_content_type_valid
        CHECK (content_type IN ('movie', 'series')),
    CONSTRAINT viewing_sessions_episode_only_for_series
        CHECK (episode_id IS NULL OR content_type = 'series'),
    CONSTRAINT viewing_sessions_territory_valid
        CHECK (territory ~ '^[A-Z]{2}$'),
    CONSTRAINT viewing_sessions_status_valid
        CHECK (status IN ('pending_payment', 'ready', 'active', 'ended', 'cancelled', 'expired')),

    -- A snapshot always carries at least one territory (activation guarantees
    -- it on the licensing side); a session never runs with no territory.
    CONSTRAINT viewing_sessions_territories_present
        CHECK (array_length(license_territories, 1) >= 1),
    CONSTRAINT viewing_sessions_max_viewers_positive
        CHECK (max_viewers >= 1),
    CONSTRAINT viewing_sessions_duration_positive
        CHECK (max_session_duration_seconds >= 1),

    -- A session only reaches 'ready' after a successful payment was confirmed,
    -- so from 'ready' onwards a payment is always linked. 'pending_payment',
    -- 'cancelled' and 'expired' may or may not have one.
    CONSTRAINT viewing_sessions_paid_states_have_payment
        CHECK (payment_id IS NOT NULL OR status IN ('pending_payment', 'cancelled', 'expired')),

    -- The derived timestamps only exist for the matching state. started_at
    -- survives once the session has started, so an ended session still knows
    -- when it started.
    CONSTRAINT viewing_sessions_started_at_consistency
        CHECK (started_at IS NULL OR status IN ('active', 'ended')),
    CONSTRAINT viewing_sessions_ended_at_consistency
        CHECK (ended_at IS NULL OR status = 'ended'),
    CONSTRAINT viewing_sessions_cancelled_at_consistency
        CHECK (cancelled_at IS NULL OR status = 'cancelled'),
    CONSTRAINT viewing_sessions_expired_at_consistency
        CHECK (expired_at IS NULL OR status = 'expired')
);

-- Supports listing a room's sessions, newest first.
CREATE INDEX viewing_sessions_room_idx
    ON viewing_sessions (room_id, created_at DESC, id DESC);

-- Supports listing a user's organised sessions.
CREATE INDEX viewing_sessions_organizer_idx
    ON viewing_sessions (organizer_id, created_at DESC, id DESC);

-- Supports filtering by state and future reconciliation.
CREATE INDEX viewing_sessions_status_idx ON viewing_sessions (status);

-- Supports finding the session a payment belongs to.
CREATE INDEX viewing_sessions_payment_idx
    ON viewing_sessions (payment_id) WHERE payment_id IS NOT NULL;

-- A participant of a session. Rows are effectively append-only: one row per
-- join; leaving marks the row 'left' and records left_at; joining again adds a
-- new row. The partial unique index below is the storage-level guarantee that
-- an account never has two active participation rows in the same session, and
-- it also makes a repeated join idempotent under concurrency.
CREATE TABLE viewing_participants (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id uuid        NOT NULL REFERENCES viewing_sessions (id) ON DELETE CASCADE,
    account_id uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,
    role       text        NOT NULL,
    state      text        NOT NULL DEFAULT 'active',
    joined_at  timestamptz NOT NULL DEFAULT now(),
    left_at    timestamptz,

    CONSTRAINT viewing_participants_role_valid
        CHECK (role IN ('organizer', 'viewer')),
    CONSTRAINT viewing_participants_state_valid
        CHECK (state IN ('active', 'left')),

    -- An active participant has no leave time; a participant who has left
    -- always has one.
    CONSTRAINT viewing_participants_left_at_consistency
        CHECK ((state = 'active' AND left_at IS NULL)
            OR (state = 'left'   AND left_at IS NOT NULL))
);

-- At most one active participation row per account and session. This is the
-- database guarantee behind "one account, one active participant record".
CREATE UNIQUE INDEX viewing_participants_active_key
    ON viewing_participants (session_id, account_id)
    WHERE state = 'active';

-- Supports loading and counting a session's participants.
CREATE INDEX viewing_participants_session_idx
    ON viewing_participants (session_id, state);

-- Supports finding the sessions a user takes part in.
CREATE INDEX viewing_participants_account_idx
    ON viewing_participants (account_id);

-- The session guard enforces the rules the application must not be able to
-- violate even by a bug or a manual statement:
--
--   * the identity, content selection and captured licence snapshot of a
--     session never change after creation;
--   * a linked payment may be set once (NULL -> a payment id) and never
--     changed or cleared afterwards;
--   * the status only moves along the allowed transitions:
--       pending_payment -> ready | cancelled | expired
--       ready           -> active | cancelled | expired
--       active          -> ended
--   * the derived timestamps are set by the transition and are not otherwise
--     editable;
--   * updated_at always reflects the last change.
CREATE FUNCTION viewing_sessions_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.room_id IS DISTINCT FROM OLD.room_id
       OR NEW.content_id IS DISTINCT FROM OLD.content_id
       OR NEW.content_type IS DISTINCT FROM OLD.content_type
       OR NEW.episode_id IS DISTINCT FROM OLD.episode_id
       OR NEW.organizer_id IS DISTINCT FROM OLD.organizer_id
       OR NEW.territory IS DISTINCT FROM OLD.territory
       OR NEW.license_id IS DISTINCT FROM OLD.license_id
       OR NEW.terms_version_id IS DISTINCT FROM OLD.terms_version_id
       OR NEW.terms_version IS DISTINCT FROM OLD.terms_version
       OR NEW.allows_group_viewing IS DISTINCT FROM OLD.allows_group_viewing
       OR NEW.max_viewers IS DISTINCT FROM OLD.max_viewers
       OR NEW.max_session_duration_seconds IS DISTINCT FROM OLD.max_session_duration_seconds
       OR NEW.license_valid_from IS DISTINCT FROM OLD.license_valid_from
       OR NEW.license_valid_until IS DISTINCT FROM OLD.license_valid_until
       OR NEW.license_territories IS DISTINCT FROM OLD.license_territories
       OR NEW.snapshot_effective_at IS DISTINCT FROM OLD.snapshot_effective_at
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'viewing session % immutable fields cannot be modified', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    IF OLD.payment_id IS NOT NULL AND NEW.payment_id IS DISTINCT FROM OLD.payment_id THEN
        RAISE EXCEPTION 'viewing session % payment link cannot be changed once set', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    IF NEW.status IS DISTINCT FROM OLD.status THEN
        IF NOT (
            (OLD.status = 'pending_payment' AND NEW.status IN ('ready', 'cancelled', 'expired'))
            OR (OLD.status = 'ready' AND NEW.status IN ('active', 'cancelled', 'expired'))
            OR (OLD.status = 'active' AND NEW.status = 'ended')
        ) THEN
            RAISE EXCEPTION 'illegal viewing session status transition % -> %', OLD.status, NEW.status
                USING ERRCODE = 'check_violation';
        END IF;

        IF NEW.status = 'active' THEN
            NEW.started_at := now();
        ELSIF NEW.status = 'ended' THEN
            NEW.ended_at := now();
        ELSIF NEW.status = 'cancelled' THEN
            NEW.cancelled_at := now();
        ELSIF NEW.status = 'expired' THEN
            NEW.expired_at := now();
        END IF;
    ELSIF NEW.started_at IS DISTINCT FROM OLD.started_at
       OR NEW.ended_at IS DISTINCT FROM OLD.ended_at
       OR NEW.cancelled_at IS DISTINCT FROM OLD.cancelled_at
       OR NEW.expired_at IS DISTINCT FROM OLD.expired_at THEN
        RAISE EXCEPTION 'viewing session % timestamps cannot be modified directly', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    NEW.updated_at := now();
    RETURN NEW;
END;
$$;

CREATE TRIGGER viewing_sessions_guard
    BEFORE UPDATE ON viewing_sessions
    FOR EACH ROW EXECUTE FUNCTION viewing_sessions_guard();

-- The participant guard enforces that a participant's identity and role are
-- frozen, that an active row may only become 'left' (leaving records left_at),
-- that a left row is final (rejoining inserts a new row), and that the organiser
-- can never leave a session — the organiser is always counted among the viewers
-- and cannot be removed to leave a session inconsistent.
CREATE FUNCTION viewing_participants_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.session_id IS DISTINCT FROM OLD.session_id
       OR NEW.account_id IS DISTINCT FROM OLD.account_id
       OR NEW.role IS DISTINCT FROM OLD.role
       OR NEW.joined_at IS DISTINCT FROM OLD.joined_at THEN
        RAISE EXCEPTION 'viewing participant % identity cannot be modified', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    IF OLD.role = 'organizer' AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION 'viewing participant % is the organiser and cannot change state', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    IF OLD.state = 'left' THEN
        RAISE EXCEPTION 'viewing participant % has left and cannot be changed', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;

    IF NEW.state = 'left' AND NEW.left_at IS NULL THEN
        NEW.left_at := now();
    END IF;

    RETURN NEW;
END;
$$;

CREATE TRIGGER viewing_participants_guard
    BEFORE UPDATE ON viewing_participants
    FOR EACH ROW EXECUTE FUNCTION viewing_participants_guard();

-- Participants are not deleted on their own: deleting an active participant
-- would silently drop someone from a session. The one allowed deletion is the
-- cascade that removes a session: by then the parent row is already gone, so
-- the lookup below finds nothing and the cascade proceeds.
CREATE FUNCTION viewing_participants_delete_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM viewing_sessions WHERE id = OLD.session_id) THEN
        RAISE EXCEPTION 'viewing participant % cannot be deleted', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER viewing_participants_delete_guard
    BEFORE DELETE ON viewing_participants
    FOR EACH ROW EXECUTE FUNCTION viewing_participants_delete_guard();

-- The session's viewer limit comes from the captured licence snapshot and must
-- never be exceeded, even if several participants join at once. A plain CHECK
-- cannot count rows in another table, so this is a deferred constraint trigger:
-- it is checked at COMMIT, when the transaction is whole. The service also
-- locks the session row and pre-checks the count, but this is the storage-level
-- safety net against a limit breach under concurrency.
CREATE FUNCTION viewing_participants_limit_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_session_id uuid;
    v_max        integer;
    v_active     integer;
BEGIN
    v_session_id := COALESCE(NEW.session_id, OLD.session_id);

    SELECT max_viewers INTO v_max FROM viewing_sessions WHERE id = v_session_id;
    IF NOT FOUND THEN
        -- The session is gone (for example during a cascade delete); nothing
        -- left to validate.
        RETURN NULL;
    END IF;

    SELECT count(*) INTO v_active
    FROM viewing_participants
    WHERE session_id = v_session_id AND state = 'active';

    IF v_active > v_max THEN
        RAISE EXCEPTION
            'viewing session % exceeds its viewer limit (% > %)',
            v_session_id, v_active, v_max
            USING ERRCODE = 'check_violation';
    END IF;

    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER viewing_participants_limit_guard
    AFTER INSERT OR UPDATE OR DELETE ON viewing_participants
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION viewing_participants_limit_guard();
