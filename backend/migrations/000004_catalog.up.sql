-- 000004_catalog.up.sql
--
-- Catalog module tables: content entries (movies and series), the seasons of a
-- series and the episodes of a season.
--
-- The catalog module owns these tables. At this stage the catalog is read-only
-- through the public API: there is no create/edit endpoint yet, so rows are
-- inserted only by tests or by future tooling. No other module writes these
-- tables, and the catalog never writes to another module's tables.
--
-- Licensing (what a given user is allowed to watch) is a separate, not yet
-- implemented module. The "status" column here only describes whether an entry
-- is published in the catalog at all; it is not a per-user access right.

CREATE TABLE catalog_contents (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    content_type text        NOT NULL,
    title        text        NOT NULL,
    description  text        NOT NULL DEFAULT '',
    -- A link or resource identifier for the poster; not a playback URL.
    poster       text,
    release_year integer,
    -- 'available' entries may be served by the read API; 'hidden' entries are
    -- never revealed by it. The richer notion of per-user availability belongs
    -- to the licensing module.
    status       text        NOT NULL DEFAULT 'available',
    created_at   timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT catalog_contents_type_valid
        CHECK (content_type IN ('movie', 'series')),
    CONSTRAINT catalog_contents_title_length
        CHECK (char_length(title) BETWEEN 1 AND 300),
    CONSTRAINT catalog_contents_release_year_valid
        CHECK (release_year IS NULL OR release_year BETWEEN 1888 AND 2100),
    CONSTRAINT catalog_contents_status_valid
        CHECK (status IN ('available', 'hidden')),

    -- Target for the composite foreign key from catalog_seasons below. It is
    -- redundant with the primary key on its own, but lets a season reference
    -- the content and its type together, so a movie can never own a season.
    CONSTRAINT catalog_contents_id_type_key UNIQUE (id, content_type)
);

-- Supports the default catalog listing: available content, newest first.
CREATE INDEX catalog_contents_status_idx
    ON catalog_contents (status, created_at DESC, id DESC);

-- Supports filtering the listing by content type.
CREATE INDEX catalog_contents_type_status_idx
    ON catalog_contents (content_type, status, created_at DESC, id DESC);

CREATE TABLE catalog_seasons (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    content_id    uuid        NOT NULL,
    -- Seasons only ever belong to a series. Together with the composite foreign
    -- key below this structurally prevents a movie from owning a season: a
    -- season's (content_id, 'series') pair can only reference a series row.
    content_type  text        NOT NULL DEFAULT 'series',
    season_number integer     NOT NULL,
    title         text,
    description   text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT catalog_seasons_content_type_is_series
        CHECK (content_type = 'series'),
    CONSTRAINT catalog_seasons_number_positive
        CHECK (season_number > 0),
    CONSTRAINT catalog_seasons_title_length
        CHECK (title IS NULL OR char_length(title) BETWEEN 1 AND 300),

    -- A season number is unique within its series.
    CONSTRAINT catalog_seasons_number_key UNIQUE (content_id, season_number),

    -- Deleting a series removes its seasons and, through them, its episodes.
    CONSTRAINT catalog_seasons_content_fk
        FOREIGN KEY (content_id, content_type)
        REFERENCES catalog_contents (id, content_type) ON DELETE CASCADE
);

CREATE TABLE catalog_episodes (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- An episode cannot exist without its season; deleting a season removes
    -- its episodes.
    season_id        uuid        NOT NULL REFERENCES catalog_seasons (id) ON DELETE CASCADE,
    episode_number   integer     NOT NULL,
    title            text        NOT NULL,
    description      text        NOT NULL DEFAULT '',
    duration_seconds integer,
    release_date     date,
    created_at       timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT catalog_episodes_number_positive
        CHECK (episode_number > 0),
    CONSTRAINT catalog_episodes_title_length
        CHECK (char_length(title) BETWEEN 1 AND 300),
    CONSTRAINT catalog_episodes_duration_positive
        CHECK (duration_seconds IS NULL OR duration_seconds > 0),

    -- An episode number is unique within its season.
    CONSTRAINT catalog_episodes_number_key UNIQUE (season_id, episode_number)
);
