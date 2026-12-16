-- 000014_accounts_role.up.sql
--
-- Account role for the identity module.
--
-- Why this exists: Vera needs a small, extensible notion of an account role so
-- that a privileged account (an administrator) can manage the content catalog.
-- Until now every account was equivalent. This migration adds a single role
-- column with a deliberately tiny, closed set of values for the first version:
--
--   * 'user'  - an ordinary account (the default for every account);
--   * 'admin' - an account allowed to perform administrative operations.
--
-- The default is 'user' so existing rows and every future registration are
-- ordinary accounts with no extra privileges. In particular, public
-- registration never grants 'admin': it inserts no role and therefore gets the
-- column default. Granting 'admin' is a trusted, out-of-band operation (see the
-- identity module's bootstrap mechanism), never something a client can request.
--
-- The set of roles is extensible: adding a future role means extending the
-- CHECK constraint and the Go role type together, in one place.
--
-- The identity module owns this column; it does not change how other modules
-- reference accounts (they still reference accounts by id only).

ALTER TABLE accounts ADD COLUMN role text NOT NULL DEFAULT 'user';

ALTER TABLE accounts
    ADD CONSTRAINT accounts_role_valid
        CHECK (role IN ('user', 'admin'));
