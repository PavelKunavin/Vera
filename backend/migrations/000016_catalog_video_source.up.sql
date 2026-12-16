-- 000016_catalog_video_source.up.sql
--
-- Video source reference for a catalog entry.
--
-- Why this exists: an administrator preparing a film needs to record where its
-- video comes from, so a viewing session can later resolve a playable source.
-- This migration adds a single nullable video_source column.
--
-- IMPORTANT: this is a *reference* only. Vera does not host, transcode or stream
-- video, and this column is deliberately not a playback URL with embedded
-- tokens. It records the agreed location of the media (for example an
-- object-store key or an identifier the future playback/token service will
-- resolve). Issuing a real, per-session playback URL or token is a separate,
-- later concern (the media-delivery / DRM integration), and is NOT implemented
-- here. Storing the reference is the correct integration foundation: it lets an
-- admin describe the content now without pretending the delivery path exists.
--
-- The column is nullable, so no existing row is affected; content without a
-- source simply cannot be played until one is provided.

ALTER TABLE catalog_contents ADD COLUMN video_source text;

-- A source reference, once given, is a non-empty string of bounded length.
ALTER TABLE catalog_contents
    ADD CONSTRAINT catalog_contents_video_source_length
        CHECK (video_source IS NULL OR char_length(video_source) BETWEEN 1 AND 2000);
