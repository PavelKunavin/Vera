-- 000013_catalog_duration.up.sql
--
-- Feature-film duration in the catalog.
--
-- Why this exists: until now the catalog stored a duration only for episodes
-- (catalog_episodes.duration_seconds). A feature film had none, so viewing could
-- not bound a seek for a movie session and had to fall back to "unknown -> no
-- bound". This migration gives a movie its own duration while keeping the two
-- kinds of content each with exactly one duration:
--
--   * a movie  -> catalog_contents.duration_ms          (this migration, milliseconds)
--   * an episode -> catalog_episodes.duration_seconds   (pre-existing, seconds)
--
-- There is deliberately no second, competing duration for the same content:
-- series have no single duration, so duration_ms is only allowed on movies.
--
-- Safety of the migration:
--   * the column is added as NULL and no existing row is backfilled, so no
--     content gets an invented duration;
--   * a NULL duration means "unknown": such content is simply not admitted to
--     viewing until a real duration is provided at content-preparation time.
--
-- The catalog owns only this column: it stores the duration and guarantees it is
-- a truthful, positive value. What a duration change means for a running
-- viewing session is deliberately NOT modelled here. The catalog does not read
-- or write the viewing module's tables (no trigger, no cross-module SQL): a
-- change to metadata must never silently corrupt stored playback state, and
-- viewing re-validates the bound against the current duration on every seek.
-- See the README's "Границы позиции seek" and the viewing module for that rule.

ALTER TABLE catalog_contents ADD COLUMN duration_ms bigint;

-- A duration, once known, is always a positive number of milliseconds.
ALTER TABLE catalog_contents
    ADD CONSTRAINT catalog_contents_duration_positive
        CHECK (duration_ms IS NULL OR duration_ms > 0);

-- Only a movie has a single duration. A series is watched episode by episode,
-- so it never carries a duration of its own; this keeps the duration a single,
-- unambiguous value per kind of content.
ALTER TABLE catalog_contents
    ADD CONSTRAINT catalog_contents_duration_movie_only
        CHECK (duration_ms IS NULL OR content_type = 'movie');
