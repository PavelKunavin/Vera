-- 000005_licensing.up.sql
--
-- Licensing module tables: content licenses, their versioned terms and the
-- territories a terms version applies to.
--
-- The licensing module owns these tables. It references the catalog module's
-- catalog_contents table through a foreign key only: licensing never writes to
-- catalog tables, it only records which catalog entry a license is about. This
-- mirrors how cinemaroom references identity's accounts table.
--
-- What this module deliberately does not model: real rights-holder
-- integrations, legal documents, signatures, revenue-share calculations,
-- payments, DRM or playback. It records whether a catalog entry may be used
-- for a shared remote viewing session, and under which conditions.
--
-- Deletion policy for catalog content: licenses.content_id references
-- catalog_contents(id) ON DELETE RESTRICT. Catalog content that still has a
-- license cannot be deleted, so a license can never become orphaned. Removing
-- a license (and with it its terms) is an explicit act; content deletion can no
-- longer silently leave licenses behind.

CREATE TABLE licenses (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- The catalog entry this license is about. A series license covers the
    -- series and its episodes; no per-season or per-episode licenses are
    -- created without a real need.
    content_id   uuid        NOT NULL REFERENCES catalog_contents (id) ON DELETE RESTRICT,
    -- Rights holder or counterparty, and the internal contract/document
    -- reference. These are identifiers only; no legal documents are stored.
    licensor     text        NOT NULL,
    contract_ref text        NOT NULL,
    -- Lifecycle status. Only 'active' licenses can be used for a session.
    status       text        NOT NULL DEFAULT 'draft',
    created_at   timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT licenses_status_valid
        CHECK (status IN ('draft', 'active', 'suspended', 'revoked')),
    CONSTRAINT licenses_licensor_length
        CHECK (char_length(licensor) BETWEEN 1 AND 200),
    CONSTRAINT licenses_contract_ref_length
        CHECK (char_length(contract_ref) BETWEEN 1 AND 200)
);

-- Supports loading the licenses of one catalog entry, which is the main read
-- for the availability check.
CREATE INDEX licenses_content_idx ON licenses (content_id);

CREATE TABLE license_terms_versions (
    id                            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    license_id                    uuid        NOT NULL REFERENCES licenses (id) ON DELETE CASCADE,
    -- Version number, unique within the license. It is assigned by the service
    -- as max(version) + 1 under a row lock; the unique constraint below is the
    -- safety net.
    version                       integer     NOT NULL,

    -- Terms fields. They are nullable so that an incomplete draft can exist;
    -- activating a version requires all of them (see the completeness CHECK
    -- and the territory guard below), so a session never runs on partial terms.
    allows_group_viewing          boolean,
    max_viewers                   integer,
    max_session_duration_seconds  integer,
    -- Validity window is half-open [valid_from, valid_until); valid_until may
    -- be absent for an open-ended license. Timestamps are used rather than
    -- plain dates so the active version can be resolved at a precise moment.
    valid_from                    timestamptz,
    valid_until                   timestamptz,

    created_at                    timestamptz NOT NULL DEFAULT now(),
    -- Non-null once the version is activated. Activated versions are the ones
    -- that participate in the availability check, and they are immutable.
    activated_at                  timestamptz,

    CONSTRAINT license_terms_version_positive
        CHECK (version > 0),
    CONSTRAINT license_terms_max_viewers_positive
        CHECK (max_viewers IS NULL OR max_viewers >= 1),
    CONSTRAINT license_terms_duration_positive
        CHECK (max_session_duration_seconds IS NULL OR max_session_duration_seconds >= 1),
    CONSTRAINT license_terms_validity_order
        CHECK (valid_until IS NULL OR valid_from IS NULL OR valid_until > valid_from),

    -- An activated version must be complete: every condition that decides
    -- availability is present. This makes fail-open impossible at the storage
    -- layer, because a version missing a condition simply cannot be activated.
    CONSTRAINT license_terms_complete_when_activated CHECK (
        activated_at IS NULL OR (
            allows_group_viewing IS NOT NULL
            AND max_viewers IS NOT NULL
            AND max_session_duration_seconds IS NOT NULL
            AND valid_from IS NOT NULL
            AND (valid_until IS NULL OR valid_until > valid_from)
        )
    ),

    -- A version number is unique within its license.
    CONSTRAINT license_terms_version_key UNIQUE (license_id, version)
);

-- Supports loading a license's versions in order.
CREATE INDEX license_terms_versions_license_idx
    ON license_terms_versions (license_id, version);

-- Supports resolving the activated version(s) of a license.
CREATE INDEX license_terms_versions_active_idx
    ON license_terms_versions (license_id)
    WHERE activated_at IS NOT NULL;

CREATE TABLE license_terms_territories (
    terms_id     uuid NOT NULL REFERENCES license_terms_versions (id) ON DELETE CASCADE,
    -- ISO 3166-1 alpha-2 country code, upper case. The shape is validated;
    -- whether the code is an actually assigned country is not checked here.
    country_code text NOT NULL,
    PRIMARY KEY (terms_id, country_code),
    CONSTRAINT license_terms_territories_country_valid
        CHECK (country_code ~ '^[A-Z]{2}$')
);

-- An activated version must not change. A BEFORE UPDATE trigger rejects any
-- update of a row whose previous state was already activated, so a session
-- that captured a terms version cannot be silently affected by a later edit.
CREATE FUNCTION license_terms_immutable_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.activated_at IS NOT NULL THEN
        RAISE EXCEPTION 'license terms version % is activated and cannot be modified', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER license_terms_immutable_guard
    BEFORE UPDATE ON license_terms_versions
    FOR EACH ROW EXECUTE FUNCTION license_terms_immutable_guard();

-- The territories of an activated version are frozen too: adding, changing or
-- removing a territory after activation would change the effective terms just
-- as much as editing a field. During a cascade delete of the parent license
-- the version row is already gone, so a NOT FOUND lookup lets the cascade
-- proceed while a direct edit of a live activated version is still rejected.
CREATE FUNCTION license_terms_territories_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_terms_id  uuid;
    v_activated timestamptz;
BEGIN
    v_terms_id := COALESCE(NEW.terms_id, OLD.terms_id);
    SELECT activated_at INTO v_activated FROM license_terms_versions WHERE id = v_terms_id;
    IF NOT FOUND THEN
        RETURN COALESCE(NEW, OLD);
    END IF;
    IF v_activated IS NOT NULL THEN
        RAISE EXCEPTION 'territories of activated license terms version % cannot be modified', v_terms_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN COALESCE(NEW, OLD);
END;
$$;

CREATE TRIGGER license_terms_territories_guard
    BEFORE INSERT OR UPDATE OR DELETE ON license_terms_territories
    FOR EACH ROW EXECUTE FUNCTION license_terms_territories_guard();

-- Activation itself must leave at least one territory in place. This cannot be
-- a plain CHECK on the version row, because the territories live in another
-- table and are inserted before the version is activated. A deferred
-- constraint trigger is checked at COMMIT, when the transaction is whole, so
-- inserting territories and then activating the version passes, while an
-- activation that would leave no territory fails.
CREATE FUNCTION license_terms_assert_territories() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_count integer;
BEGIN
    IF NEW.activated_at IS NULL THEN
        RETURN NULL;
    END IF;
    SELECT count(*) INTO v_count FROM license_terms_territories WHERE terms_id = NEW.id;
    IF v_count < 1 THEN
        RAISE EXCEPTION 'activated license terms version % must have at least one territory', NEW.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER license_terms_assert_territories
    AFTER INSERT OR UPDATE ON license_terms_versions
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION license_terms_assert_territories();
