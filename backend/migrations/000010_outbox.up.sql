-- 000010_outbox.up.sql
--
-- Platform-level transactional outbox.
--
-- Business modules publish events here *in the same transaction* as the
-- business change that caused them, so an event can never be recorded without
-- its cause (or vice versa). A separate consumer (the realtime module) reads
-- the table through the platform outbox package and fans events out to
-- subscribed WebSocket clients. This table is owned by the platform, not by
-- any business module: business modules may only write to it through the
-- outbox package, and consumers only read it through the same package.
--
-- The outbox is deliberately NOT a universal event platform: it stores an
-- opaque topic, type and JSON payload, and nothing else. It is the minimal,
-- durable foundation the realtime transport needs. It is not a guarantee of
-- delivery to any particular client: a stored event survives restarts, but
-- WebSocket delivery is best-effort (see the realtime module). Clients
-- de-duplicate by event_id, which is stable across reads.
--
-- Events are append-only and effectively immutable: they are the audit trail
-- of what happened, so updates and deletes are refused by triggers below.
-- Retention/compaction is intentionally not implemented at this stage; a later
-- migration can add it, and would replace the delete guard deliberately.

CREATE TABLE outbox_events (
    -- A global, monotonically increasing sequence used as the read cursor.
    -- Gaps are possible (a rolled-back transaction consumes nothing) but order
    -- is stable, which is all the cursor needs.
    seq         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,

    -- A stable, globally unique event identifier. It is the value clients use
    -- to de-duplicate a redelivered event, so it must never change.
    event_id    uuid        NOT NULL DEFAULT gen_random_uuid(),

    -- The routing topic, for example 'room:<uuid>' or 'session:<uuid>'. The
    -- outbox treats it as an opaque string; the realtime module decides which
    -- topics exist and who may subscribe to them.
    topic       text        NOT NULL,

    -- The event type, for example 'chat.message.created'. Also opaque here;
    -- the publishing module owns its meaning.
    type        text        NOT NULL,

    -- The event body as JSON. Opaque to the outbox and to realtime: only the
    -- publishing module and the subscribed client interpret it. It must never
    -- contain secrets (credentials, session tokens, message hashes).
    payload     jsonb       NOT NULL,

    created_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT outbox_events_event_id_key UNIQUE (event_id),
    CONSTRAINT outbox_events_topic_not_empty CHECK (length(topic) > 0),
    CONSTRAINT outbox_events_type_not_empty CHECK (length(type) > 0)
);

-- The primary key (seq) already serves the read cursor: the consumer reads
-- "everything after the last seen seq" in ascending order. No extra index is
-- needed for that access path, and none is added to avoid redundant writes.

-- Events are immutable: an existing event is never modified, so the recorded
-- history cannot be rewritten.
CREATE FUNCTION outbox_events_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'outbox event % is immutable', OLD.event_id
        USING ERRCODE = 'check_violation';
END;
$$;

CREATE TRIGGER outbox_events_immutable
    BEFORE UPDATE ON outbox_events
    FOR EACH ROW EXECUTE FUNCTION outbox_events_immutable();

-- A delete would erase an event that a consumer may not have delivered yet.
-- There is no cascade that removes events; every delete is refused until a
-- future retention migration deliberately relaxes this.
CREATE FUNCTION outbox_events_delete_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'outbox event % cannot be deleted', OLD.event_id
        USING ERRCODE = 'check_violation';
END;
$$;

CREATE TRIGGER outbox_events_delete_guard
    BEFORE DELETE ON outbox_events
    FOR EACH ROW EXECUTE FUNCTION outbox_events_delete_guard();
