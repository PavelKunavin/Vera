-- 000015_cinemaroom_selection.up.sql
--
-- Current film selection for a cinema room.
--
-- Why this exists: a cinema room owner chooses which catalog entry the room is
-- currently about, so members can see the selection and the owner can start a
-- viewing session for it. Until now a room carried no content selection at all.
-- This migration adds a nullable selection and a small version counter:
--
--   * selected_content_id - the catalog entry currently selected for the room,
--     or NULL when nothing is selected. It is intentionally NOT a foreign key:
--     the catalog module owns catalog_contents, and cinemaroom must not write
--     to or hold a hard reference into another module's table. The catalog id
--     is validated through the catalog module's public interface when the
--     selection is set, exactly as viewing validates a room id through
--     cinemaroom's interface.
--
--   * selection_version - a monotonically increasing counter bumped on every
--     change of the selection (including clearing it). It is a room-state
--     version, separate from any outbox cursor, chat sequence or playback
--     revision, so a client can tell a stale selection apart from the current
--     one after a reconnect. It is deliberately NOT the realtime delivery
--     cursor (see the architecture decision on independent counters).
--
--   * selected_at - when the selection was last changed, or NULL when nothing
--     is selected.
--
-- The columns are nullable / defaulted, so no existing row is affected and a
-- room simply has no selection until its owner sets one.

ALTER TABLE cinema_rooms ADD COLUMN selected_content_id uuid;
ALTER TABLE cinema_rooms ADD COLUMN selection_version bigint NOT NULL DEFAULT 0;
ALTER TABLE cinema_rooms ADD COLUMN selected_at timestamptz;

-- A selection, once made, always carries the moment it was made.
ALTER TABLE cinema_rooms
    ADD CONSTRAINT cinema_rooms_selection_consistency
        CHECK ((selected_content_id IS NULL AND selected_at IS NULL)
            OR (selected_content_id IS NOT NULL AND selected_at IS NOT NULL));
