package catalog

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Service implements the catalog read use cases (listing content, reading one
// entry, and reading the seasons of a series and the episodes of a season) and
// the administrative write use cases (creating, editing and publishing a film).
// Its dependencies are injected explicitly and it holds no global state.
//
// The read use cases are public; the administrative write use cases are only
// reachable through the HTTP adapter's authorization layer. The catalog itself
// has no notion of users or roles.
type Service struct {
	store           *store
	logger          *slog.Logger
	defaultPageSize int
	maxPageSize     int

	// licensing validates a film's licence-terms binding. It is optional: when
	// it is not supplied, a write that carries a binding is refused rather than
	// stored unverified. It is nil only in tests that do not exercise bindings.
	licensing Licensing
}

// NewService builds the catalog service on top of the given pool. Zero Config
// fields fall back to the documented defaults.
func NewService(pool *pgxpool.Pool, cfg Config, logger *slog.Logger) *Service {
	if cfg.DefaultPageSize <= 0 {
		cfg.DefaultPageSize = DefaultPageSize
	}
	if cfg.MaxPageSize <= 0 {
		cfg.MaxPageSize = MaxPageSize
	}
	// A default larger than the maximum would be nonsensical; clamp it.
	if cfg.DefaultPageSize > cfg.MaxPageSize {
		cfg.DefaultPageSize = cfg.MaxPageSize
	}

	return &Service{
		store:           newStore(pool),
		logger:          logger,
		defaultPageSize: cfg.DefaultPageSize,
		maxPageSize:     cfg.MaxPageSize,
		licensing:       cfg.Licensing,
	}
}

// Page is a resolved, validated page request.
type Page struct {
	Limit  int
	Offset int
}

// resolvePage validates a requested limit/offset pair and fills in the default
// page size. A limit of zero means "use the default". A negative limit or
// offset, or a limit above the configured maximum, is ErrInvalidFilter.
func (s *Service) resolvePage(limit, offset int) (Page, error) {
	if offset < 0 {
		return Page{}, ErrInvalidFilter
	}
	if limit < 0 {
		return Page{}, ErrInvalidFilter
	}
	if limit == 0 {
		limit = s.defaultPageSize
	}
	if limit > s.maxPageSize {
		return Page{}, ErrInvalidFilter
	}
	return Page{Limit: limit, Offset: offset}, nil
}

// ListContents returns one page of published content, newest first. An optional
// filter restricts the listing to a single content type. The order is stable so
// pagination never skips or repeats entries. An empty result is a non-nil empty
// slice.
func (s *Service) ListContents(ctx context.Context, filter ListFilter) ([]Content, Page, error) {
	if filter.Type != "" && !filter.Type.Valid() {
		return nil, Page{}, ErrInvalidFilter
	}

	page, err := s.resolvePage(filter.Limit, filter.Offset)
	if err != nil {
		return nil, Page{}, err
	}

	contents, err := s.store.listContents(ctx, string(filter.Type), page.Limit, page.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	if contents == nil {
		contents = []Content{}
	}
	return contents, page, nil
}

// GetContent returns one published entry. A missing entry and a hidden (not
// published) entry are both ErrNotFound, so hidden content is never disclosed.
func (s *Service) GetContent(ctx context.Context, id string) (Content, error) {
	if !isUUID(id) {
		return Content{}, ErrNotFound
	}

	content, err := s.store.getContent(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return Content{}, ErrNotFound
		}
		return Content{}, err
	}
	return content, nil
}

// ListSeasons returns one page of a series' seasons ordered by season number.
// The content must exist and be published; otherwise the result is ErrNotFound.
// A movie has no seasons, so its season list is legitimately empty.
func (s *Service) ListSeasons(ctx context.Context, contentID string, limit, offset int) ([]Season, Page, error) {
	if !isUUID(contentID) {
		return nil, Page{}, ErrNotFound
	}

	page, err := s.resolvePage(limit, offset)
	if err != nil {
		return nil, Page{}, err
	}

	// Confirm the entry exists and is published before returning anything;
	// this also keeps a movie's season list an empty list, not an error.
	if _, err := s.store.getContent(ctx, contentID); err != nil {
		if isNotFound(err) {
			return nil, Page{}, ErrNotFound
		}
		return nil, Page{}, err
	}

	seasons, err := s.store.listSeasons(ctx, contentID, page.Limit, page.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	if seasons == nil {
		seasons = []Season{}
	}
	return seasons, page, nil
}

// ListEpisodes returns one page of a season's episodes ordered by episode
// number. The season must exist and its parent series must be published;
// otherwise the result is ErrNotFound.
func (s *Service) ListEpisodes(ctx context.Context, seasonID string, limit, offset int) ([]Episode, Page, error) {
	if !isUUID(seasonID) {
		return nil, Page{}, ErrNotFound
	}

	page, err := s.resolvePage(limit, offset)
	if err != nil {
		return nil, Page{}, err
	}

	// getSeason joins the parent content, so a season whose series is hidden
	// (or a missing season) is not disclosed.
	if _, err := s.store.getSeason(ctx, seasonID); err != nil {
		if isNotFound(err) {
			return nil, Page{}, ErrNotFound
		}
		return nil, Page{}, err
	}

	episodes, err := s.store.listEpisodes(ctx, seasonID, page.Limit, page.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	if episodes == nil {
		episodes = []Episode{}
	}
	return episodes, page, nil
}

// GetEpisode returns one episode together with the id of the catalog entry it
// belongs to, but only when the episode exists and its parent series is
// published. A missing episode, or one whose series is hidden, is ErrNotFound.
// It is the read a caller uses to verify that a chosen episode actually belongs
// to a given content, so a session's content selection is never ambiguous.
func (s *Service) GetEpisode(ctx context.Context, episodeID string) (EpisodeContext, error) {
	if !isUUID(episodeID) {
		return EpisodeContext{}, ErrNotFound
	}

	episode, contentID, err := s.store.getEpisode(ctx, episodeID)
	if err != nil {
		if isNotFound(err) {
			return EpisodeContext{}, ErrNotFound
		}
		return EpisodeContext{}, err
	}
	return EpisodeContext{Episode: episode, ContentID: contentID}, nil
}
