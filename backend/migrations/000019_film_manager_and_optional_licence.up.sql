-- 000019_film_manager_and_optional_licence.up.sql
--
-- Two prototype-scope changes, each self-contained:
--
-- 1. An optional licence snapshot for a viewing session.
--
--    Until now a session always captured a licence snapshot at creation and
--    every snapshot column was NOT NULL. The early prototype, however, runs
--    with test content that has no real ContentLicense at all (see the
--    architecture decision: "for an early prototype test content and a demo
--    payment are assumed"). Refusing to create a session because no licence
--    exists would make the whole end-to-end prototype unusable, and inventing a
--    fake licence row or a sentinel id would corrupt the licence model.
--
--    So a session's licence snapshot becomes optional: when a session is
--    created without a licence (only ever allowed in development/test, enforced
--    in the application), every snapshot column is NULL. NULL means exactly
--    "no licence snapshot captured" and never a fabricated licence. When a
--    licence exists the snapshot is captured exactly as before and remains
--    immutable (the guard is unchanged).
--
--    The presence check below is the storage-level invariant that keeps the two
--    states from being mixed: a snapshot is either entirely absent or entirely
--    present. license_valid_until is already optional within a present snapshot
--    (an open-ended licence), so it is not part of the completeness rule.
--
-- 2. A third cinema room role, "film_manager".
--
--    The room owner may delegate the right to choose the room's film to one
--    member without handing over the room. The role is a membership role, so it
--    is stored in cinema_room_members and returned with the member list; the
--    assignment rules live in the application (only the owner assigns or
--    revokes, the assignee must be a member, and the role can only change the
--    selection before a session starts).

-- --- 1. Optional licence snapshot ------------------------------------------------

ALTER TABLE viewing_sessions
    ALTER COLUMN license_id                   DROP NOT NULL,
    ALTER COLUMN terms_version_id             DROP NOT NULL,
    ALTER COLUMN terms_version               DROP NOT NULL,
    ALTER COLUMN allows_group_viewing        DROP NOT NULL,
    ALTER COLUMN max_viewers                 DROP NOT NULL,
    ALTER COLUMN max_session_duration_seconds DROP NOT NULL,
    ALTER COLUMN license_valid_from          DROP NOT NULL,
    ALTER COLUMN license_territories         DROP NOT NULL,
    ALTER COLUMN snapshot_effective_at       DROP NOT NULL;

-- A snapshot is all-or-nothing: either every column is NULL (no licence was
-- captured) or every column except the already-optional license_valid_until is
-- present. This prevents a half-populated snapshot that could be mistaken for a
-- real one.
ALTER TABLE viewing_sessions
    ADD CONSTRAINT viewing_sessions_license_snapshot_presence
        CHECK (
            (license_id IS NULL
                AND terms_version_id IS NULL
                AND terms_version IS NULL
                AND allows_group_viewing IS NULL
                AND max_viewers IS NULL
                AND max_session_duration_seconds IS NULL
                AND license_valid_from IS NULL
                AND license_territories IS NULL
                AND snapshot_effective_at IS NULL)
            OR
            (license_id IS NOT NULL
                AND terms_version_id IS NOT NULL
                AND terms_version IS NOT NULL
                AND allows_group_viewing IS NOT NULL
                AND max_viewers IS NOT NULL
                AND max_session_duration_seconds IS NOT NULL
                AND license_valid_from IS NOT NULL
                AND license_territories IS NOT NULL
                AND snapshot_effective_at IS NOT NULL)
        );

-- The existing licence CHECKs (territories present, positive viewer count,
-- positive duration) compare against a possibly-NULL value and therefore
-- already tolerate a NULL column: a CHECK only rejects a row when its
-- expression is FALSE, and "NULL >= 1" / "array_length(NULL, 1) >= 1" evaluate
-- to NULL. They therefore keep rejecting a present-but-invalid snapshot while
-- allowing an absent one, and are left unchanged.

-- When a session becomes active the watch deadline is derived from the snapshot
-- (max duration, clamped to the licence end). A session without a snapshot has
-- no licence-imposed duration, so no deadline: the existing guard already
-- yields NULL for it, because every operand of the arithmetic is NULL. No guard
-- change is required.

-- --- 2. Film Manager role ---------------------------------------------------------

ALTER TABLE cinema_room_members
    DROP CONSTRAINT cinema_room_members_role_valid;
ALTER TABLE cinema_room_members
    ADD CONSTRAINT cinema_room_members_role_valid
        CHECK (role IN ('owner', 'member', 'film_manager'));

-- The owner invariant (exactly one owner member per room) is unchanged: the
-- partial unique index and the deferred owner guard both key on role = 'owner',
-- so an extra non-owner role cannot affect them. At most one film manager per
-- room is enforced by the application (the store demotes the previous one when a
-- new one is assigned), not by a partial index, because the role is a
-- delegation that can be moved freely between members.
