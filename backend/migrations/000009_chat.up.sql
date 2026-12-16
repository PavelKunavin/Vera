-- 000009_chat.up.sql
--
-- Chat module table: the persistent, text-only message history of a cinema
-- room.
--
-- Chat belongs to the cinema room, not to a viewing session. A room may host
-- any number of viewing sessions over its life, and the conversation is shared
-- across all of them, so a message references only a room_id (plus its sender
-- and text). It is deliberately NOT tied to a viewing session: ending or
-- cancelling a session never removes a message, and no session id is stored
-- here. Realtime delivery is a separate, later module; chat itself is pure
-- REST over this table.
--
-- Ownership: the chat module owns this table. It references identity's accounts
-- table through a foreign key only, for the sender, and never writes to
-- identity tables. A cinema room is referenced as a plain uuid (NOT a foreign
-- key): the cinemaroom module owns its tables, and a message's room — and the
-- sender's membership of it — are validated through cinemaroom's public
-- interface at send/read time. This mirrors how viewing keeps a plain room_id.
--
-- Messages are first-version immutable and permanent: an existing message is
-- never edited or deleted (see the guard triggers below). There is no
-- moderation yet; a later migration can relax this if moderation is approved.

-- A chat message. Rows are append-only: identity, sender, room, content and
-- creation time never change.
CREATE TABLE chat_messages (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),

    -- The cinema room this message belongs to. Owned by the cinemaroom module;
    -- a plain uuid here, checked against cinemaroom's public interface. Not a
    -- foreign key, because the room is another module's row.
    room_id           uuid        NOT NULL,

    -- The sender. Supplied by trusted internal context (the authenticated
    -- account), never by an untrusted client field. A sender account cannot be
    -- deleted while their messages exist: history must not silently disappear,
    -- so ON DELETE RESTRICT is used rather than CASCADE.
    sender_id         uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,

    -- The client-generated UUID used as the idempotency key for a send. It
    -- makes a retried send return the message it already created instead of
    -- duplicating it, and lets the same key with different content be detected
    -- as a conflict. It is unique per (room, sender): scoping the key to its
    -- sender means one account's key can never collide with another's, so a key
    -- can never be used to retrieve (or clash with) a message sent by someone
    -- else.
    client_message_id uuid        NOT NULL,

    -- The message text. Stored exactly as sent (not trimmed), so formatting is
    -- preserved. It must contain at least one non-whitespace character and is
    -- bounded in characters (Unicode code points), matching the service's
    -- validation so storage and application agree.
    content           text        NOT NULL,

    created_at        timestamptz NOT NULL DEFAULT now(),

    -- A message must contain at least one non-whitespace character.
    CONSTRAINT chat_messages_content_not_blank
        CHECK (content ~ '[^[:space:]]'),
    -- A message is bounded in characters (Unicode code points), not bytes, so
    -- a short Cyrillic or emoji message is not rejected for its byte length.
    CONSTRAINT chat_messages_content_length
        CHECK (char_length(content) <= 2000)
);

-- The idempotency key is unique per (room, sender): a retried send by the same
-- account with the same key returns the original message; reusing the key with
-- different content is a conflict. Scoping to the sender means the key can
-- never address (or collide with) another account's message, and this is also
-- the storage-level guarantee against a duplicate a concurrent retry could
-- otherwise create.
CREATE UNIQUE INDEX chat_messages_room_sender_client_key
    ON chat_messages (room_id, sender_id, client_message_id);

-- The main history index: supports reading a room's messages in the stable
-- order (created_at, id) used for cursor pagination, both directions. Newest
-- pages scan it forward.
CREATE INDEX chat_messages_room_created_idx
    ON chat_messages (room_id, created_at DESC, id DESC);

-- Messages are immutable: an existing message is never modified, so its
-- recorded text and identity are preserved.
CREATE FUNCTION chat_messages_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'chat message % is immutable', OLD.id
        USING ERRCODE = 'check_violation';
END;
$$;

CREATE TRIGGER chat_messages_immutable
    BEFORE UPDATE ON chat_messages
    FOR EACH ROW EXECUTE FUNCTION chat_messages_immutable();

-- Messages cannot be deleted through ordinary statements either, which would
-- rewrite history just as much as editing them. There is no parent row with a
-- cascade here (a message has no foreign key to a room), so every delete is
-- refused. Moderation, if approved later, will arrive with its own migration.
CREATE FUNCTION chat_messages_delete_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'chat message % cannot be deleted', OLD.id
        USING ERRCODE = 'check_violation';
END;
$$;

CREATE TRIGGER chat_messages_delete_guard
    BEFORE DELETE ON chat_messages
    FOR EACH ROW EXECUTE FUNCTION chat_messages_delete_guard();
