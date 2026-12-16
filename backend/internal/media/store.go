package media

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store holds the SQL queries owned by the media module. It is unexported so
// that other modules cannot bypass the Service and reach the table directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// assetColumns is the column list shared by the asset queries, kept in one place
// so scanning stays in sync.
const assetColumns = `id, kind, content_id, original_filename, content_type, size_bytes, storage_key, created_by, created_at`

// scanAsset reads one asset row in the order of assetColumns.
func scanAsset(row pgx.Row) (Asset, error) {
	var (
		a    Asset
		kind string
	)
	err := row.Scan(
		&a.ID, &kind, &a.ContentID, &a.OriginalFilename, &a.ContentType,
		&a.SizeBytes, &a.StorageKey, &a.CreatedBy, &a.CreatedAt,
	)
	if err != nil {
		return Asset{}, err
	}
	a.Kind = Kind(kind)
	return a, nil
}

// insertAsset records a new asset's metadata and returns it.
func (s *store) insertAsset(ctx context.Context, p Asset) (Asset, error) {
	const q = `
INSERT INTO media_assets (
    kind, content_id, original_filename, content_type, size_bytes, storage_key, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING ` + assetColumns

	a, err := scanAsset(s.pool.QueryRow(ctx, q,
		string(p.Kind), p.ContentID, p.OriginalFilename, p.ContentType,
		p.SizeBytes, p.StorageKey, p.CreatedBy,
	))
	if err != nil {
		if isUniqueViolation(err) {
			return Asset{}, errAlreadyExists
		}
		if isForeignKeyViolation(err) {
			return Asset{}, errUnknownReference
		}
		return Asset{}, fmt.Errorf("insert asset: %w", err)
	}
	return a, nil
}

// replaceAssetByContent atomically replaces the asset of one kind for a catalog
// entry: it removes the existing row and inserts the new one in a single
// transaction, so the content never has two assets of the same kind and never
// briefly has none. It returns the new asset and the storage key of the asset it
// removed (so the caller can delete the old blob after the commit).
//
// A missing existing row is not an error: the new asset is inserted, and the
// returned replaced key is empty. This makes a replace tolerate a concurrent
// delete.
func (s *store) replaceAssetByContent(ctx context.Context, p Asset, contentID string, kind Kind) (Asset, string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Asset{}, "", fmt.Errorf("begin replace asset: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var replacedKey string
	err = tx.QueryRow(ctx,
		`DELETE FROM media_assets WHERE content_id = $1 AND kind = $2 RETURNING storage_key`,
		contentID, string(kind),
	).Scan(&replacedKey)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, "", fmt.Errorf("delete replaced asset: %w", err)
	}

	a, err := scanAsset(tx.QueryRow(ctx, `
INSERT INTO media_assets (
    kind, content_id, original_filename, content_type, size_bytes, storage_key, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING `+assetColumns,
		string(p.Kind), p.ContentID, p.OriginalFilename, p.ContentType,
		p.SizeBytes, p.StorageKey, p.CreatedBy,
	))
	if err != nil {
		if isForeignKeyViolation(err) {
			return Asset{}, "", errUnknownReference
		}
		return Asset{}, "", fmt.Errorf("insert replacement asset: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Asset{}, "", fmt.Errorf("commit replace asset: %w", err)
	}
	return a, replacedKey, nil
}

// getAsset returns one asset by id. A missing row yields errRowNotFound.
func (s *store) getAsset(ctx context.Context, id string) (Asset, error) {
	const q = `SELECT ` + assetColumns + ` FROM media_assets WHERE id = $1`
	a, err := scanAsset(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, errRowNotFound
	}
	if err != nil {
		return Asset{}, fmt.Errorf("get asset: %w", err)
	}
	return a, nil
}

// getAssetByContent resolves the asset of one kind for a catalog entry. A
// missing row (no such asset) yields errRowNotFound.
func (s *store) getAssetByContent(ctx context.Context, contentID string, kind Kind) (Asset, error) {
	const q = `SELECT ` + assetColumns + ` FROM media_assets WHERE content_id = $1 AND kind = $2`
	a, err := scanAsset(s.pool.QueryRow(ctx, q, contentID, string(kind)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, errRowNotFound
	}
	if err != nil {
		return Asset{}, fmt.Errorf("get asset by content: %w", err)
	}
	return a, nil
}

// listAssetsByContent returns every asset of a catalog entry.
func (s *store) listAssetsByContent(ctx context.Context, contentID string) ([]Asset, error) {
	const q = `SELECT ` + assetColumns + ` FROM media_assets WHERE content_id = $1 ORDER BY kind`
	rows, err := s.pool.Query(ctx, q, contentID)
	if err != nil {
		return nil, fmt.Errorf("list assets: %w", err)
	}
	defer rows.Close()

	var out []Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, fmt.Errorf("scan asset: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list assets: %w", err)
	}
	return out, nil
}

// deleteAsset removes an asset's metadata and returns the removed row, so the
// caller can delete the blob after the transaction commits. A missing row
// yields errRowNotFound.
func (s *store) deleteAsset(ctx context.Context, id string) (Asset, error) {
	const q = `DELETE FROM media_assets WHERE id = $1 RETURNING ` + assetColumns
	a, err := scanAsset(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, errRowNotFound
	}
	if err != nil {
		return Asset{}, fmt.Errorf("delete asset: %w", err)
	}
	return a, nil
}
