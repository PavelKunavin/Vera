package catalog

import (
	"context"
	"errors"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/licensing"
)

// Licensing is the subset of the licensing module the catalog service needs to
// validate a licence-terms binding. It is defined here (at the consumer), so the
// catalog depends on behaviour rather than a concrete type and can be tested
// with a fake. The catalog never creates, interprets or enforces licence terms:
// it only records that a film is bound to prepared terms, after confirming the
// terms version exists through this interface. Availability is still decided
// solely by the licensing module's own check.
type Licensing interface {
	GetTermsVersion(ctx context.Context, id string) (licensing.TermsVersion, error)
}

// maxDescriptionLength bounds a film's synopsis. The database stores text with
// no explicit bound, so this is a deliberate, generous application limit that
// keeps a single request (and row) a sane size; it is not a statement about
// what a synopsis may contain.
const maxDescriptionLength = 5000

// maxVideoSourceLength matches the database CHECK constraint on video_source so
// validation and storage agree.
const maxVideoSourceLength = 2000

// release year bounds, matching the database CHECK constraint.
const (
	minReleaseYear = 1888
	maxReleaseYear = 2100
)

// validateFilmParams trims and validates a film's fields, returning a normalised
// copy. It enforces exactly the rules the database enforces (title length,
// release-year range, positive duration, video-source length) plus the bounded
// description, so a validated value can never be rejected by the schema.
func validateFilmParams(p FilmParams) (FilmParams, error) {
	out := p

	out.Title = strings.TrimSpace(p.Title)
	if n := len([]rune(out.Title)); n < 1 || n > 300 {
		return FilmParams{}, ErrInvalidInput
	}

	out.Description = strings.TrimSpace(p.Description)
	if len([]rune(out.Description)) > maxDescriptionLength {
		return FilmParams{}, ErrInvalidInput
	}

	if p.Poster != nil {
		poster := strings.TrimSpace(*p.Poster)
		if poster == "" {
			// An empty poster is "no poster", not an empty string.
			out.Poster = nil
		} else {
			out.Poster = &poster
		}
	}

	if p.ReleaseYear != nil {
		if *p.ReleaseYear < minReleaseYear || *p.ReleaseYear > maxReleaseYear {
			return FilmParams{}, ErrInvalidInput
		}
	}

	if p.DurationMS != nil && *p.DurationMS <= 0 {
		return FilmParams{}, ErrInvalidInput
	}

	if p.VideoSource != nil {
		source := strings.TrimSpace(*p.VideoSource)
		if n := len([]rune(source)); n < 1 || n > maxVideoSourceLength {
			return FilmParams{}, ErrInvalidInput
		}
		out.VideoSource = &source
	}

	if p.LicenseTermsVersionID != nil {
		termsID := strings.TrimSpace(*p.LicenseTermsVersionID)
		if termsID == "" {
			out.LicenseTermsVersionID = nil
		} else {
			if !isUUID(termsID) {
				return FilmParams{}, ErrInvalidInput
			}
			out.LicenseTermsVersionID = &termsID
		}
	}

	return out, nil
}

// CreateFilm creates a film (movie) that is not yet published, returning its
// administrative view. The film starts hidden so an incomplete entry is never
// visible in the public catalog until it is explicitly published. A licence
// terms binding, when supplied, must reference terms that exist in the
// licensing module; an unknown binding is refused rather than stored.
func (s *Service) CreateFilm(ctx context.Context, p FilmParams) (FilmBinding, error) {
	params, err := validateFilmParams(p)
	if err != nil {
		return FilmBinding{}, err
	}
	if err := s.requireTermsExist(ctx, params.LicenseTermsVersionID); err != nil {
		return FilmBinding{}, err
	}
	// A new film is hidden (unpublished) until PublishFilm is called.
	return s.store.createFilm(ctx, params, StatusHidden)
}

// EditFilm replaces the editable fields of a film. A film that does not exist
// (or a non-film entry) is ErrNotFound. The status is not changed here: use
// PublishFilm to publish or unpublish. A supplied licence binding must reference
// existing terms.
func (s *Service) EditFilm(ctx context.Context, id string, p FilmParams) (FilmBinding, error) {
	if !isUUID(id) {
		return FilmBinding{}, ErrNotFound
	}
	params, err := validateFilmParams(p)
	if err != nil {
		return FilmBinding{}, err
	}
	if err := s.requireTermsExist(ctx, params.LicenseTermsVersionID); err != nil {
		return FilmBinding{}, err
	}
	b, err := s.store.updateFilm(ctx, id, params)
	if err != nil {
		if isNotFound(err) {
			return FilmBinding{}, ErrNotFound
		}
		return FilmBinding{}, err
	}
	return b, nil
}

// PublishFilm makes a film visible in the public catalog (status available).
// A film that does not exist (or a non-film entry) is ErrNotFound. Publishing an
// already-published film is idempotent.
func (s *Service) PublishFilm(ctx context.Context, id string) (FilmBinding, error) {
	return s.setFilmStatus(ctx, id, StatusAvailable)
}

// UnpublishFilm hides a film from the public catalog (status hidden), without
// deleting it. A film that does not exist (or a non-film entry) is ErrNotFound.
// Unpublishing an already-hidden film is idempotent.
func (s *Service) UnpublishFilm(ctx context.Context, id string) (FilmBinding, error) {
	return s.setFilmStatus(ctx, id, StatusHidden)
}

// setFilmStatus changes a film's publication status, mapping a missing row to
// ErrNotFound.
func (s *Service) setFilmStatus(ctx context.Context, id string, status Status) (FilmBinding, error) {
	if !isUUID(id) {
		return FilmBinding{}, ErrNotFound
	}
	b, err := s.store.setFilmStatus(ctx, id, status)
	if err != nil {
		if isNotFound(err) {
			return FilmBinding{}, ErrNotFound
		}
		return FilmBinding{}, err
	}
	return b, nil
}

// GetFilm returns a film's administrative view, including hidden films, so an
// administrator can read what they manage. A missing or non-film entry is
// ErrNotFound.
func (s *Service) GetFilm(ctx context.Context, id string) (FilmBinding, error) {
	if !isUUID(id) {
		return FilmBinding{}, ErrNotFound
	}
	b, err := s.store.getFilmAdmin(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return FilmBinding{}, ErrNotFound
		}
		return FilmBinding{}, err
	}
	return b, nil
}

// ListFilms returns one page of films for administrators, including hidden
// ones, optionally filtered by status. An empty status includes both. An
// invalid status or page is ErrInvalidFilter.
func (s *Service) ListFilms(ctx context.Context, filter AdminFilter) ([]FilmBinding, Page, error) {
	if filter.Type != "" && filter.Type != ContentTypeMovie {
		// Administrative film management is films only at this stage.
		return nil, Page{}, ErrInvalidFilter
	}
	if filter.Status != "" && filter.Status != StatusAvailable && filter.Status != StatusHidden {
		return nil, Page{}, ErrInvalidFilter
	}
	page, err := s.resolvePage(filter.Limit, filter.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	films, err := s.store.listFilmsAdmin(ctx, string(filter.Status), page.Limit, page.Offset)
	if err != nil {
		return nil, Page{}, err
	}
	if films == nil {
		films = []FilmBinding{}
	}
	return films, page, nil
}

// requireTermsExist confirms, through the licensing module's public interface,
// that a supplied licence-terms binding references real terms. A nil binding is
// accepted. An unknown binding is ErrInvalidInput, so a film can never be bound
// to terms that do not exist.
func (s *Service) requireTermsExist(ctx context.Context, termsID *string) error {
	if termsID == nil {
		return nil
	}
	if s.licensing == nil {
		// Without a licensing module the service cannot verify a binding, so
		// it refuses one rather than storing it unchecked.
		return ErrInvalidInput
	}
	if _, err := s.licensing.GetTermsVersion(ctx, *termsID); err != nil {
		if errors.Is(err, licensing.ErrNotFound) {
			return ErrInvalidInput
		}
		return err
	}
	return nil
}
