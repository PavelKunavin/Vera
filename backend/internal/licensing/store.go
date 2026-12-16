package licensing

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store holds the SQL queries owned by the licensing module. It is unexported
// so that other modules cannot bypass the Service and reach the tables
// directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// licenseColumns is the column list shared by the license queries, kept in one
// place so scanning stays in sync.
const licenseColumns = `id, content_id, licensor, contract_ref, status, created_at`

// scanLicense reads one license row in the order of licenseColumns.
func scanLicense(row pgx.Row) (License, error) {
	var (
		l  License
		st string
	)
	if err := row.Scan(&l.ID, &l.ContentID, &l.Licensor, &l.ContractRef, &st, &l.CreatedAt); err != nil {
		return License{}, err
	}
	l.Status = Status(st)
	return l, nil
}

// createLicense inserts a license in the draft status and returns it.
func (s *store) createLicense(ctx context.Context, p LicenseParams) (License, error) {
	const q = `
INSERT INTO licenses (content_id, licensor, contract_ref, status)
VALUES ($1, $2, $3, 'draft')
RETURNING ` + licenseColumns

	l, err := scanLicense(s.pool.QueryRow(ctx, q, p.ContentID, p.Licensor, p.ContractRef))
	if err != nil {
		return License{}, fmt.Errorf("create license: %w", err)
	}
	return l, nil
}

// getLicense returns a license by id, or errRowNotFound.
func (s *store) getLicense(ctx context.Context, id string) (License, error) {
	const q = `SELECT ` + licenseColumns + ` FROM licenses WHERE id = $1`

	l, err := scanLicense(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return License{}, errRowNotFound
	}
	if err != nil {
		return License{}, fmt.Errorf("get license: %w", err)
	}
	return l, nil
}

// setLicenseStatus updates a license's status and returns the updated row. It
// refuses to change a revoked license: revocation is final. The check and the
// update run in one transaction with the row locked, so a concurrent change
// cannot slip between them.
func (s *store) setLicenseStatus(ctx context.Context, id string, status Status) (License, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return License{}, fmt.Errorf("begin set status transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const lockQ = `SELECT status FROM licenses WHERE id = $1 FOR UPDATE`
	var current string
	err = tx.QueryRow(ctx, lockQ, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return License{}, errRowNotFound
	}
	if err != nil {
		return License{}, fmt.Errorf("lock license: %w", err)
	}
	if Status(current) == StatusRevoked {
		return License{}, errLicenseRevoked
	}

	const updateQ = `
UPDATE licenses
SET status = $2
WHERE id = $1
RETURNING ` + licenseColumns

	l, err := scanLicense(tx.QueryRow(ctx, updateQ, id, string(status)))
	if err != nil {
		return License{}, fmt.Errorf("update license status: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return License{}, fmt.Errorf("commit set status transaction: %w", err)
	}
	return l, nil
}

// createTermsVersion adds a new terms version to a license. The version number
// is max(existing) + 1, computed under a lock on the parent license so
// concurrent callers cannot pick the same number. A revoked license is final
// and cannot receive new versions. The version is inserted only; its
// territories are inserted alongside it in the same transaction.
func (s *store) createTermsVersion(ctx context.Context, licenseID string, p TermsParams, territories []string) (TermsVersion, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TermsVersion{}, fmt.Errorf("begin create terms transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const lockQ = `SELECT status FROM licenses WHERE id = $1 FOR UPDATE`
	var status string
	err = tx.QueryRow(ctx, lockQ, licenseID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return TermsVersion{}, errRowNotFound
	}
	if err != nil {
		return TermsVersion{}, fmt.Errorf("lock license: %w", err)
	}
	if Status(status) == StatusRevoked {
		return TermsVersion{}, errLicenseRevoked
	}

	const nextQ = `SELECT coalesce(max(version), 0) + 1 FROM license_terms_versions WHERE license_id = $1`
	var version int
	if err := tx.QueryRow(ctx, nextQ, licenseID).Scan(&version); err != nil {
		return TermsVersion{}, fmt.Errorf("next version number: %w", err)
	}

	const insertQ = `
INSERT INTO license_terms_versions (
    license_id, version, allows_group_viewing, max_viewers,
    max_session_duration_seconds, valid_from, valid_until
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, license_id, version, allows_group_viewing, max_viewers,
          max_session_duration_seconds, valid_from, valid_until, created_at, activated_at`

	tv, err := scanTermsVersion(tx.QueryRow(ctx, insertQ,
		licenseID, version, p.AllowsGroupViewing, p.MaxViewers,
		p.MaxSessionDurationSeconds, p.ValidFrom, p.ValidUntil,
	))
	if err != nil {
		return TermsVersion{}, fmt.Errorf("insert terms version: %w", err)
	}

	if err := insertTerritories(ctx, tx, tv.ID, territories); err != nil {
		return TermsVersion{}, err
	}
	tv.Territories = territories

	if err := tx.Commit(ctx); err != nil {
		return TermsVersion{}, fmt.Errorf("commit create terms transaction: %w", err)
	}
	return tv, nil
}

// insertTerritories inserts the territories of a terms version.
func insertTerritories(ctx context.Context, tx pgx.Tx, termsID string, territories []string) error {
	const q = `INSERT INTO license_terms_territories (terms_id, country_code) VALUES ($1, $2)`
	for _, code := range territories {
		if _, err := tx.Exec(ctx, q, termsID, code); err != nil {
			return fmt.Errorf("insert territory %q: %w", code, err)
		}
	}
	return nil
}

// scanTermsVersion reads one terms version row in the fixed order used by the
// queries below. Territories are loaded separately.
func scanTermsVersion(row pgx.Row) (TermsVersion, error) {
	var tv TermsVersion
	err := row.Scan(
		&tv.ID, &tv.LicenseID, &tv.Version,
		&tv.AllowsGroupViewing, &tv.MaxViewers, &tv.MaxSessionDurationSeconds,
		&tv.ValidFrom, &tv.ValidUntil, &tv.CreatedAt, &tv.ActivatedAt,
	)
	if err != nil {
		return TermsVersion{}, err
	}
	return tv, nil
}

// termsVersionColumns is the column list shared by the terms version queries.
const termsVersionColumns = `id, license_id, version, allows_group_viewing, max_viewers,
    max_session_duration_seconds, valid_from, valid_until, created_at, activated_at`

// getTermsVersion returns a terms version, with its territories, by id.
func (s *store) getTermsVersion(ctx context.Context, id string) (TermsVersion, error) {
	const q = `SELECT ` + termsVersionColumns + ` FROM license_terms_versions WHERE id = $1`

	tv, err := scanTermsVersion(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return TermsVersion{}, errRowNotFound
	}
	if err != nil {
		return TermsVersion{}, fmt.Errorf("get terms version: %w", err)
	}

	territories, err := s.listTerritories(ctx, id)
	if err != nil {
		return TermsVersion{}, err
	}
	tv.Territories = territories
	return tv, nil
}

// listTermsVersions returns every version of a license, ordered by version
// number, each with its territories. Old versions are always listed, so the
// full history is available.
func (s *store) listTermsVersions(ctx context.Context, licenseID string) ([]TermsVersion, error) {
	const q = `
SELECT ` + termsVersionColumns + `
FROM license_terms_versions
WHERE license_id = $1
ORDER BY version`

	rows, err := s.pool.Query(ctx, q, licenseID)
	if err != nil {
		return nil, fmt.Errorf("list terms versions: %w", err)
	}
	defer rows.Close()

	var out []TermsVersion
	for rows.Next() {
		tv, err := scanTermsVersion(rows)
		if err != nil {
			return nil, fmt.Errorf("scan terms version: %w", err)
		}
		out = append(out, tv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list terms versions: %w", err)
	}

	for i := range out {
		territories, err := s.listTerritories(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Territories = territories
	}
	return out, nil
}

// listTerritories returns the country codes of a terms version in a stable
// order.
func (s *store) listTerritories(ctx context.Context, termsID string) ([]string, error) {
	const q = `
SELECT country_code
FROM license_terms_territories
WHERE terms_id = $1
ORDER BY country_code`

	rows, err := s.pool.Query(ctx, q, termsID)
	if err != nil {
		return nil, fmt.Errorf("list territories: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, fmt.Errorf("scan territory: %w", err)
		}
		out = append(out, code)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list territories: %w", err)
	}
	return out, nil
}

// activateTermsVersion marks a terms version active. The row is updated only
// when it is not already active, so re-activating is idempotent and never
// trips the immutability trigger. The completeness and territory requirements
// are enforced by the database (a CHECK and a deferred constraint trigger) at
// COMMIT, so this method cannot activate an incomplete version.
func (s *store) activateTermsVersion(ctx context.Context, id string) (TermsVersion, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TermsVersion{}, fmt.Errorf("begin activate transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const updateQ = `
UPDATE license_terms_versions
SET activated_at = now()
WHERE id = $1 AND activated_at IS NULL
RETURNING ` + termsVersionColumns

	tv, err := scanTermsVersion(tx.QueryRow(ctx, updateQ, id))
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the version does not exist, or it is already activated.
		// Reading it back under the same transaction distinguishes the two
		// and makes a repeated activation a no-op.
		const q = `SELECT ` + termsVersionColumns + ` FROM license_terms_versions WHERE id = $1`
		existing, getErr := scanTermsVersion(tx.QueryRow(ctx, q, id))
		if errors.Is(getErr, pgx.ErrNoRows) {
			return TermsVersion{}, errRowNotFound
		}
		if getErr != nil {
			return TermsVersion{}, fmt.Errorf("read terms version: %w", getErr)
		}
		// Already active: return it unchanged. Commit releases the
		// transaction without writing anything.
		if err := tx.Commit(ctx); err != nil {
			return TermsVersion{}, fmt.Errorf("commit activate transaction: %w", err)
		}
		territories, lerr := s.listTerritories(ctx, existing.ID)
		if lerr != nil {
			return TermsVersion{}, lerr
		}
		existing.Territories = territories
		return existing, nil
	}
	if err != nil {
		return TermsVersion{}, fmt.Errorf("activate terms version: %w", err)
	}

	// Committing runs the deferred territory constraint; an activation with no
	// territory fails here.
	if err := tx.Commit(ctx); err != nil {
		return TermsVersion{}, fmt.Errorf("commit activate transaction: %w", err)
	}

	territories, err := s.listTerritories(ctx, tv.ID)
	if err != nil {
		return TermsVersion{}, err
	}
	tv.Territories = territories
	return tv, nil
}

// availabilityData is a consistent snapshot of everything the availability
// check reads: every license of a content entry and every activated terms
// version of those licenses, with territories attached. It is loaded in one
// read-only transaction so the check cannot observe a half-applied change.
type availabilityData struct {
	Licenses []License
	Versions []TermsVersion
}

// loadAvailabilityData loads the licenses of a content entry and the activated
// terms versions that belong to them, in a single consistent read. Versions of
// non-active licenses are included; the Service decides what is applicable.
func (s *store) loadAvailabilityData(ctx context.Context, contentID string) (availabilityData, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return availabilityData{}, fmt.Errorf("begin availability transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const licensesQ = `
SELECT ` + licenseColumns + `
FROM licenses
WHERE content_id = $1
ORDER BY created_at, id`

	var data availabilityData
	rows, err := tx.Query(ctx, licensesQ, contentID)
	if err != nil {
		return availabilityData{}, fmt.Errorf("list licenses: %w", err)
	}
	for rows.Next() {
		l, err := scanLicense(rows)
		if err != nil {
			rows.Close()
			return availabilityData{}, fmt.Errorf("scan license: %w", err)
		}
		data.Licenses = append(data.Licenses, l)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return availabilityData{}, fmt.Errorf("list licenses: %w", err)
	}
	rows.Close()

	if len(data.Licenses) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return availabilityData{}, fmt.Errorf("commit availability transaction: %w", err)
		}
		return data, nil
	}

	// Activated terms versions for this content, whatever the license status.
	const versionsQ = `
SELECT ` + termsVersionColumns + `
FROM license_terms_versions
WHERE activated_at IS NOT NULL
  AND license_id IN (SELECT id FROM licenses WHERE content_id = $1)
ORDER BY license_id, version`

	rows, err = tx.Query(ctx, versionsQ, contentID)
	if err != nil {
		return availabilityData{}, fmt.Errorf("list activated terms: %w", err)
	}
	for rows.Next() {
		tv, err := scanTermsVersion(rows)
		if err != nil {
			rows.Close()
			return availabilityData{}, fmt.Errorf("scan activated terms: %w", err)
		}
		data.Versions = append(data.Versions, tv)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return availabilityData{}, fmt.Errorf("list activated terms: %w", err)
	}
	rows.Close()

	// Territories for those versions, in one query.
	const territoriesQ = `
SELECT t.terms_id, t.country_code
FROM license_terms_territories t
WHERE t.terms_id IN (
    SELECT id FROM license_terms_versions
    WHERE activated_at IS NOT NULL
      AND license_id IN (SELECT id FROM licenses WHERE content_id = $1)
)
ORDER BY t.terms_id, t.country_code`

	byTerms := make(map[string][]string)
	rows, err = tx.Query(ctx, territoriesQ, contentID)
	if err != nil {
		return availabilityData{}, fmt.Errorf("list territories: %w", err)
	}
	for rows.Next() {
		var (
			termsID string
			code    string
		)
		if err := rows.Scan(&termsID, &code); err != nil {
			rows.Close()
			return availabilityData{}, fmt.Errorf("scan territory: %w", err)
		}
		byTerms[termsID] = append(byTerms[termsID], code)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return availabilityData{}, fmt.Errorf("list territories: %w", err)
	}
	rows.Close()

	for i := range data.Versions {
		data.Versions[i].Territories = byTerms[data.Versions[i].ID]
	}

	if err := tx.Commit(ctx); err != nil {
		return availabilityData{}, fmt.Errorf("commit availability transaction: %w", err)
	}
	return data, nil
}
