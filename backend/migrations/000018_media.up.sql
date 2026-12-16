-- 000018_media.up.sql
--
-- Media assets for catalog content: the poster image and the video file of a
-- film.
--
-- Why this exists: until now a catalog film recorded only a *reference* to
-- where its media lived (catalog_contents.poster, catalog_contents.video_source,
-- migration 000016). Vera did not host, stream or deliver the bytes, so a
-- viewing session could not actually be played. This migration gives the media
-- module its own table of stored assets, so an administrator can upload a real
-- poster and a real video, and a participant can request the video by a
-- range-capable URL.
--
-- Where the bytes live: NOT in this table. This table holds only small,
-- structured metadata (kind, declared type, size, an opaque storage key and the
-- owning catalog entry). The bytes live in the blobstore behind the media
-- module's storage port; today that is a directory on the application's filesystem
-- (see the media module and its configured storage root), and it can move to an
-- object store without changing this schema. A multi-gigabyte film therefore
-- never bloats a row, a query or a backup.
--
-- Ownership and references:
--   * the media module owns this table and is the only writer;
--   * content_id references the catalog's catalog_contents table through a
--     foreign key only: media never reads or writes catalog tables, it only
--     records which entry an asset belongs to. This mirrors how licensing
--     references catalog_contents and cinemaroom references accounts.
--   * created_by references identity's accounts table through a foreign key
--     only, so every asset is attributable to the administrator who uploaded
--     it; media never reads identity tables.
--
-- Deletion policy: deleting a catalog entry removes its assets' metadata
-- (ON DELETE CASCADE), because an asset without its content is meaningless. The
-- blob bytes are removed by the application; a stranded blob is harmless (it is
-- addressed by an opaque key that nothing references) and is swept by the
-- blobstore's temporary-file cleanup on startup. This keeps the database free
-- of any filesystem knowledge.

CREATE TABLE media_assets (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),

    -- 'poster' or 'video'. A content may have at most one of each kind (see
    -- the unique constraint below), which is all the catalog model needs.
    kind              text        NOT NULL,

    -- The catalog entry this asset belongs to, when known. Nullable so an
    -- asset can be uploaded before it is attached, but a catalog-bound upload
    -- always sets it.
    content_id        uuid        REFERENCES catalog_contents (id) ON DELETE CASCADE,

    -- The uploader-supplied file name, kept for display only. It is never used
    -- as a path and is sanitised before storage.
    original_filename text        NOT NULL,

    -- The media type the asset is served with. It is validated against a
    -- per-kind allowlist at upload time, never trusted from a raw header.
    content_type      text        NOT NULL,

    -- The stored size in bytes. Always positive.
    size_bytes        bigint      NOT NULL,

    -- The opaque key the bytes are stored under in the blobstore. Never a
    -- filesystem path and never disclosed to a client. Unique so two assets
    -- can never collide on one stored blob.
    storage_key       text        NOT NULL UNIQUE,

    -- The account that uploaded the asset.
    created_by        uuid        NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,

    created_at        timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT media_assets_kind_valid
        CHECK (kind IN ('poster', 'video')),
    CONSTRAINT media_assets_filename_length
        CHECK (char_length(original_filename) BETWEEN 1 AND 255),
    CONSTRAINT media_assets_content_type_length
        CHECK (char_length(content_type) BETWEEN 1 AND 100),
    CONSTRAINT media_assets_size_positive
        CHECK (size_bytes > 0),
    CONSTRAINT media_assets_storage_key_length
        CHECK (char_length(storage_key) BETWEEN 1 AND 256)
);

-- A content has at most one asset of each kind: one poster and one video. A
-- partial unique index on content_id+kind, so a re-upload must replace the
-- existing asset (or be refused) rather than accumulate.
CREATE UNIQUE INDEX media_assets_content_kind_key
    ON media_assets (content_id, kind)
    WHERE content_id IS NOT NULL;

-- Supports resolving a content's video (and poster) for delivery.
CREATE INDEX media_assets_content_idx ON media_assets (content_id, kind);
