package catalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store holds the SQL queries owned by the catalog module. It is unexported so
// that other modules cannot bypass the Service and reach the tables directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// contentColumns is the column list shared by the content queries, kept in one
// place so scanning stays in sync.
const contentColumns = `id, content_type, title, description, poster, release_year, duration_ms, video_source, status, created_at`

// adminContentColumns additionally carries the licence binding, which only the
// administrative read exposes.
const adminContentColumns = `id, content_type, title, description, poster, release_year, duration_ms, video_source, status, created_at, license_terms_version_id`

// scanContent reads one content row in the order of contentColumns.
func scanContent(row pgx.Row) (Content, error) {
	var (
		c    Content
		typ  string
		stat string
	)
	if err := row.Scan(&c.ID, &typ, &c.Title, &c.Description, &c.Poster, &c.ReleaseYear, &c.DurationMS, &c.VideoSource, &stat, &c.CreatedAt); err != nil {
		return Content{}, err
	}
	c.Type = ContentType(typ)
	c.Status = Status(stat)
	return c, nil
}

// scanAdminContent reads one content row in the order of adminContentColumns,
// returning the content and its licence binding (nil when unbound).
func scanAdminContent(row pgx.Row) (FilmBinding, error) {
	var (
		b    FilmBinding
		c    = &b.Content
		typ  string
		stat string
	)
	if err := row.Scan(&c.ID, &typ, &c.Title, &c.Description, &c.Poster, &c.ReleaseYear, &c.DurationMS, &c.VideoSource, &stat, &c.CreatedAt, &b.LicenseTermsVersionID); err != nil {
		return FilmBinding{}, err
	}
	c.Type = ContentType(typ)
	c.Status = Status(stat)
	return b, nil
}

// listContents returns published content, newest first. The order is stable
// (created_at, then id, both descending) so pagination never skips or repeats
// rows. When filter.Type is set the listing is restricted to that type.
func (s *store) listContents(ctx context.Context, contentType string, limit, offset int) ([]Content, error) {
	const q = `
SELECT ` + contentColumns + `
FROM catalog_contents
WHERE status = 'available'
  AND ($1 = '' OR content_type = $1)
ORDER BY created_at DESC, id DESC
LIMIT $2 OFFSET $3`

	rows, err := s.pool.Query(ctx, q, contentType, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list contents: %w", err)
	}
	defer rows.Close()

	return collectContents(rows)
}

// getContent returns a single published content row. A missing row and a
// hidden (not published) row are both reported as errRowNotFound, so the read
// API never discloses that hidden content exists.
func (s *store) getContent(ctx context.Context, id string) (Content, error) {
	const q = `
SELECT ` + contentColumns + `
FROM catalog_contents
WHERE id = $1 AND status = 'available'`

	c, err := scanContent(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Content{}, errRowNotFound
	}
	if err != nil {
		return Content{}, fmt.Errorf("get content: %w", err)
	}
	return c, nil
}

// listSeasons returns the seasons of a series ordered by season number. The
// caller is expected to have confirmed that the series exists and is published
// (via getContent), so this query only filters by content id.
func (s *store) listSeasons(ctx context.Context, contentID string, limit, offset int) ([]Season, error) {
	const q = `
SELECT id, content_id, season_number, title, description, created_at
FROM catalog_seasons
WHERE content_id = $1
ORDER BY season_number, id
LIMIT $2 OFFSET $3`

	rows, err := s.pool.Query(ctx, q, contentID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list seasons: %w", err)
	}
	defer rows.Close()

	var out []Season
	for rows.Next() {
		var s2 Season
		if err := rows.Scan(&s2.ID, &s2.ContentID, &s2.Number, &s2.Title, &s2.Description, &s2.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan season: %w", err)
		}
		out = append(out, s2)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list seasons: %w", err)
	}
	return out, nil
}

// getSeason returns a season together with the id of its parent series, but
// only when that parent is published. A missing season and a season whose
// series is hidden both yield errRowNotFound.
func (s *store) getSeason(ctx context.Context, seasonID string) (Season, error) {
	const q = `
SELECT s.id, s.content_id, s.season_number, s.title, s.description, s.created_at
FROM catalog_seasons s
JOIN catalog_contents c ON c.id = s.content_id
WHERE s.id = $1 AND c.status = 'available'`

	var season Season
	err := s.pool.QueryRow(ctx, q, seasonID).
		Scan(&season.ID, &season.ContentID, &season.Number, &season.Title, &season.Description, &season.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Season{}, errRowNotFound
	}
	if err != nil {
		return Season{}, fmt.Errorf("get season: %w", err)
	}
	return season, nil
}

// listEpisodes returns the episodes of a season ordered by episode number. The
// caller is expected to have confirmed that the season exists and that its
// series is published (via getSeason).
func (s *store) listEpisodes(ctx context.Context, seasonID string, limit, offset int) ([]Episode, error) {
	const q = `
SELECT id, season_id, episode_number, title, description, duration_seconds, release_date, created_at
FROM catalog_episodes
WHERE season_id = $1
ORDER BY episode_number, id
LIMIT $2 OFFSET $3`

	rows, err := s.pool.Query(ctx, q, seasonID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list episodes: %w", err)
	}
	defer rows.Close()

	var out []Episode
	for rows.Next() {
		var e Episode
		if err := rows.Scan(
			&e.ID, &e.SeasonID, &e.Number, &e.Title, &e.Description,
			&e.DurationSeconds, &e.ReleaseDate, &e.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan episode: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list episodes: %w", err)
	}
	return out, nil
}

// getEpisode returns an episode together with the id of the catalog entry it
// belongs to, but only when the episode exists and its parent series is
// published. A missing episode, or one whose series is hidden, both yield
// errRowNotFound.
func (s *store) getEpisode(ctx context.Context, episodeID string) (Episode, string, error) {
	const q = `
SELECT e.id, e.season_id, e.episode_number, e.title, e.description,
       e.duration_seconds, e.release_date, e.created_at, c.id
FROM catalog_episodes e
JOIN catalog_seasons s ON s.id = e.season_id
JOIN catalog_contents c ON c.id = s.content_id
WHERE e.id = $1 AND c.status = 'available'`

	var (
		e         Episode
		contentID string
	)
	err := s.pool.QueryRow(ctx, q, episodeID).Scan(
		&e.ID, &e.SeasonID, &e.Number, &e.Title, &e.Description,
		&e.DurationSeconds, &e.ReleaseDate, &e.CreatedAt, &contentID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Episode{}, "", errRowNotFound
	}
	if err != nil {
		return Episode{}, "", fmt.Errorf("get episode: %w", err)
	}
	return e, contentID, nil
}

func collectContents(rows pgx.Rows) ([]Content, error) {
	var out []Content
	for rows.Next() {
		c, err := scanContent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan content: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list contents: %w", err)
	}
	return out, nil
}

// createFilm inserts a film (movie) and returns its administrative view. The
// status is chosen by the caller (creation always goes through the Service,
// which starts a new film hidden until it is explicitly published). The
// licence-terms binding is stored as given: the Service is trusted to have
// validated it, exactly as it is trusted for any other field.
func (s *store) createFilm(ctx context.Context, p FilmParams, status Status) (FilmBinding, error) {
	const q = `
INSERT INTO catalog_contents (
    content_type, title, description, poster, release_year,
    duration_ms, video_source, license_terms_version_id, status
)
VALUES ('movie', $1, $2, $3, $4, $5, $6, $7, $8)
RETURNING ` + adminContentColumns

	b, err := scanAdminContent(s.pool.QueryRow(ctx, q,
		p.Title, p.Description, p.Poster, p.ReleaseYear,
		p.DurationMS, p.VideoSource, p.LicenseTermsVersionID, string(status),
	))
	if err != nil {
		return FilmBinding{}, fmt.Errorf("create film: %w", err)
	}
	return b, nil
}

// updateFilm replaces the editable fields of an existing movie with those in p
// (PUT semantics: a nil optional field clears that field, including the licence
// binding). The Service has already validated p. The status is not touched here.
// A non-movie, or a missing row, yields errRowNotFound.
func (s *store) updateFilm(ctx context.Context, id string, p FilmParams) (FilmBinding, error) {
	const q = `
UPDATE catalog_contents
SET title                    = $2,
    description              = $3,
    poster                   = $4,
    release_year             = $5,
    duration_ms              = $6,
    video_source             = $7,
    license_terms_version_id = $8
WHERE id = $1 AND content_type = 'movie'
RETURNING ` + adminContentColumns

	b, err := scanAdminContent(s.pool.QueryRow(ctx, q,
		id, p.Title, p.Description, p.Poster, p.ReleaseYear,
		p.DurationMS, p.VideoSource, p.LicenseTermsVersionID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return FilmBinding{}, errRowNotFound
	}
	if err != nil {
		return FilmBinding{}, fmt.Errorf("update film: %w", err)
	}
	return b, nil
}

// setFilmStatus changes a movie's publication status and returns its
// administrative view. A non-movie or a missing row yields errRowNotFound.
func (s *store) setFilmStatus(ctx context.Context, id string, status Status) (FilmBinding, error) {
	const q = `
UPDATE catalog_contents
SET status = $2
WHERE id = $1 AND content_type = 'movie'
RETURNING ` + adminContentColumns

	b, err := scanAdminContent(s.pool.QueryRow(ctx, q, id, string(status)))
	if errors.Is(err, pgx.ErrNoRows) {
		return FilmBinding{}, errRowNotFound
	}
	if err != nil {
		return FilmBinding{}, fmt.Errorf("set film status: %w", err)
	}
	return b, nil
}

// getFilmAdmin returns a movie's administrative view regardless of its status,
// so an administrator can read a hidden film. A missing row or a non-movie
// yields errRowNotFound.
func (s *store) getFilmAdmin(ctx context.Context, id string) (FilmBinding, error) {
	const q = `
SELECT ` + adminContentColumns + `
FROM catalog_contents
WHERE id = $1 AND content_type = 'movie'`

	b, err := scanAdminContent(s.pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return FilmBinding{}, errRowNotFound
	}
	if err != nil {
		return FilmBinding{}, fmt.Errorf("get film: %w", err)
	}
	return b, nil
}

// listFilmsAdmin returns one page of films for administrators, including hidden
// ones, optionally filtered by status. The order is stable (newest first, then
// id) so pagination never skips or repeats rows.
func (s *store) listFilmsAdmin(ctx context.Context, status string, limit, offset int) ([]FilmBinding, error) {
	const q = `
SELECT ` + adminContentColumns + `
FROM catalog_contents
WHERE content_type = 'movie'
  AND ($1 = '' OR status = $1)
ORDER BY created_at DESC, id DESC
LIMIT $2 OFFSET $3`

	rows, err := s.pool.Query(ctx, q, status, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list films: %w", err)
	}
	defer rows.Close()

	var out []FilmBinding
	for rows.Next() {
		b, err := scanAdminContent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan film: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list films: %w", err)
	}
	return out, nil
}
