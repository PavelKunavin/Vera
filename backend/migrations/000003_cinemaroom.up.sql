-- 000003_cinemaroom.up.sql
--
-- CinemaRoom module tables: cinema rooms, their members and invite links.
--
-- The cinemaroom module owns these tables. Account rows live in the identity
-- module (accounts): cinemaroom references them through foreign keys only, so
-- referential integrity is enforced without cinemaroom writing to identity
-- tables. Deleting an account cascades to the rooms it owns and to its
-- memberships.

CREATE TABLE cinema_rooms (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name       text        NOT NULL,
    owner_id   uuid        NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT cinema_rooms_name_length CHECK (char_length(name) BETWEEN 1 AND 100)
);

-- Supports looking up the rooms a user owns.
CREATE INDEX cinema_rooms_owner_idx ON cinema_rooms (owner_id);

CREATE TABLE cinema_room_members (
    room_id    uuid        NOT NULL REFERENCES cinema_rooms (id) ON DELETE CASCADE,
    account_id uuid        NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    role       text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, account_id),
    CONSTRAINT cinema_room_members_role_valid CHECK (role IN ('owner', 'member'))
);

-- Supports listing the rooms a user is a member of.
CREATE INDEX cinema_room_members_account_idx ON cinema_room_members (account_id);

-- At most one owner membership per room. This is enforced directly by the
-- storage layer (a partial unique index), so even a bug or a manual statement
-- cannot create a second owner row. Ownership transfer must therefore demote
-- the previous owner and promote the new one within a single statement group.
CREATE UNIQUE INDEX cinema_room_members_single_owner_idx
    ON cinema_room_members (room_id)
    WHERE role = 'owner';

-- The remaining owner invariants cannot be expressed by keys alone:
--
--   * cinema_rooms.owner_id must reference an account that is a member of the
--     room with role 'owner';
--   * a room must have exactly one owner member.
--
-- Room creation inserts cinema_rooms first and the owner membership second, in
-- one transaction, so the room is momentarily owner-less. A plain (immediate)
-- trigger would reject that legitimate intermediate state. Deferred constraint
-- triggers are checked at COMMIT, when the transaction is whole, which lets the
-- normal two-statement creation pass while still rejecting any commit that
-- leaves a room without a matching owner.
CREATE FUNCTION cinema_room_assert_owner(p_room_id uuid) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    v_owner_id    uuid;
    v_owner_count integer;
BEGIN
    -- The room may already be gone (for example during a cascade delete); in
    -- that case there is nothing left to validate.
    SELECT owner_id INTO v_owner_id FROM cinema_rooms WHERE id = p_room_id;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*) INTO v_owner_count
    FROM cinema_room_members
    WHERE room_id = p_room_id AND role = 'owner';

    IF v_owner_count <> 1 THEN
        RAISE EXCEPTION
            'cinema room % must have exactly one owner member (found %)',
            p_room_id, v_owner_count
            USING ERRCODE = 'check_violation';
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM cinema_room_members
        WHERE room_id = p_room_id
          AND role = 'owner'
          AND account_id = v_owner_id
    ) THEN
        RAISE EXCEPTION
            'cinema room % owner_id does not reference its owner member',
            p_room_id
            USING ERRCODE = 'check_violation';
    END IF;
END;
$$;

-- Trigger for cinema_rooms: validate the row's own room.
CREATE FUNCTION cinema_rooms_owner_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM cinema_room_assert_owner(NEW.id);
    RETURN NULL;
END;
$$;

-- Trigger for cinema_room_members: validate the affected room. On UPDATE the
-- old room is checked too, so a membership cannot be moved between rooms in a
-- way that leaves either room without an owner.
CREATE FUNCTION cinema_room_members_owner_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM cinema_room_assert_owner(OLD.room_id);
    ELSE
        PERFORM cinema_room_assert_owner(NEW.room_id);
        IF TG_OP = 'UPDATE' AND OLD.room_id IS DISTINCT FROM NEW.room_id THEN
            PERFORM cinema_room_assert_owner(OLD.room_id);
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER cinema_rooms_owner_guard
    AFTER INSERT OR UPDATE ON cinema_rooms
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION cinema_rooms_owner_guard();

CREATE CONSTRAINT TRIGGER cinema_room_members_owner_guard
    AFTER INSERT OR UPDATE OR DELETE ON cinema_room_members
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION cinema_room_members_owner_guard();

CREATE TABLE cinema_room_invites (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    room_id    uuid        NOT NULL REFERENCES cinema_rooms (id) ON DELETE CASCADE,
    -- Only the SHA-256 hash of the invite code is stored, never the code itself.
    code_hash  text        NOT NULL,
    created_by uuid        NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz
);

-- The raw invite code is never stored; only its hash is kept here, and it is
-- unique so a code resolves to exactly one invite.
CREATE UNIQUE INDEX cinema_room_invites_code_hash_key ON cinema_room_invites (code_hash);

-- Supports listing the invites of a room.
CREATE INDEX cinema_room_invites_room_idx ON cinema_room_invites (room_id);
