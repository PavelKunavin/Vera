-- 000008_viewing_watch_deadline.up.sql
--
-- Enforce the maximum session duration captured in a viewing session's licence
-- snapshot.
--
-- 000007 stored the licence snapshot (including max_session_duration_seconds
-- and the licence validity window) but never turned it into a bounded viewing
-- window, so an active session could run indefinitely. This migration adds an
-- explicit, persisted watch deadline that is fixed when a session becomes
-- active:
--
--     watch_deadline = started_at
--                      + max_session_duration_seconds (from the snapshot),
--                      clamped to the snapshot's license_valid_until when the
--                      licence ends sooner.
--
-- It is computed from the immutable snapshot only, so a later change to the
-- licence cannot extend it, and it is set exactly once (on the pending/ready ->
-- active transition) and frozen afterwards, so repeated requests cannot extend
-- it either. The existing state machine is unchanged: a session whose deadline
-- has passed is finished by the same active -> ended transition that already
-- exists.

ALTER TABLE viewing_sessions ADD COLUMN watch_deadline timestamptz;

-- Backfill any session that was already active (or already ended) before this
-- migration, so no pre-existing row is left without a bound and would otherwise
-- evade the enforcement. The formula is the same one the guard now applies:
-- started_at + max_session_duration_seconds, clamped to license_valid_until.
UPDATE viewing_sessions
SET watch_deadline = LEAST(
        started_at + make_interval(secs => max_session_duration_seconds),
        COALESCE(license_valid_until, started_at + make_interval(secs => max_session_duration_seconds))
    )
WHERE status IN ('active', 'ended')
  AND started_at IS NOT NULL;

-- The deadline only exists once a session has become active, and it survives
-- into 'ended' exactly like started_at does.
ALTER TABLE viewing_sessions
    ADD CONSTRAINT viewing_sessions_watch_deadline_consistency
        CHECK (watch_deadline IS NULL OR status IN ('active', 'ended'));

-- Replaces the guard created in 000007 so the deadline is computed and frozen by
-- the same rule that already owns started_at. Everything else is unchanged.
CREATE OR REPLACE FUNCTION viewing_sessions_guard() RETURNS trigger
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
            -- The permitted viewing window is fixed here, once, from the
            -- immutable snapshot: the licence's maximum duration, never later
            -- than the end of the licence validity.
            NEW.started_at := now();
            NEW.watch_deadline := NEW.started_at
                + make_interval(secs => NEW.max_session_duration_seconds);
            IF NEW.license_valid_until IS NOT NULL
               AND NEW.watch_deadline > NEW.license_valid_until THEN
                NEW.watch_deadline := NEW.license_valid_until;
            END IF;
        ELSIF NEW.status = 'ended' THEN
            NEW.ended_at := now();
        ELSIF NEW.status = 'cancelled' THEN
            NEW.cancelled_at := now();
        ELSIF NEW.status = 'expired' THEN
            NEW.expired_at := now();
        END IF;
    ELSIF NEW.started_at IS DISTINCT FROM OLD.started_at
       OR NEW.watch_deadline IS DISTINCT FROM OLD.watch_deadline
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
