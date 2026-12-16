package cinemaroom

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
)

// Service implements the cinemaroom use cases: creating rooms, listing and
// reading them, creating invites, joining by invite, leaving, setting the
// room's current film selection, and delegating the film-manager role. Its
// dependencies are injected explicitly and it holds no global state.
type Service struct {
	store     *store
	logger    *slog.Logger
	inviteTTL time.Duration
	clock     func() time.Time

	// catalog and licensing validate a film selection; sessions reports whether
	// a viewing session is in progress. All three are optional: when a
	// dependency is not configured, the corresponding selection rule is not
	// applied (see SetSelection). They are nil only in tests that do not
	// exercise selection.
	catalog   Catalog
	licensing Licensing
	sessions  SessionActivity

	// deferLicensingChecks disables the licensing gate on film selection and
	// allows choosing a film that has no licence. It is a development/test aid
	// (see config.Licensing); production never enables it. The catalog
	// publication check is never disabled by it: hidden content stays
	// unselectable.
	deferLicensingChecks bool
}

// Catalog is the subset of the catalog module the cinemaroom service needs to
// validate a film selection. It is defined here (at the consumer), so
// cinemaroom depends on behaviour rather than a concrete type.
type Catalog interface {
	GetContent(ctx context.Context, id string) (catalog.Content, error)
}

// Licensing is the subset of the licensing module the cinemaroom service needs
// to check that a selected film may be used for shared viewing. It is defined
// here (at the consumer), so cinemaroom depends on behaviour rather than a
// concrete type. The check is the licensing module's own; cinemaroom never
// duplicates or interprets licence terms.
type Licensing interface {
	CheckAvailabilityAnyTerritory(ctx context.Context, req licensing.CheckRequest) (licensing.Decision, error)
}

// NewService builds the cinemaroom service on top of the given pool. Zero
// Config fields fall back to the documented defaults.
func NewService(pool *pgxpool.Pool, cfg Config, logger *slog.Logger) *Service {
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = DefaultInviteTTL
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store:                newStore(pool),
		logger:               logger,
		inviteTTL:            cfg.InviteTTL,
		clock:                clock,
		catalog:              cfg.Catalog,
		licensing:            cfg.Licensing,
		deferLicensingChecks: cfg.DeferLicensingChecks,
	}
}

// SetSessionActivity wires the collaborator that reports whether a room has a
// viewing session in progress. It is a setter rather than a constructor
// parameter because the viewing module depends on cinemaroom (for room
// membership), so the dependency would otherwise be a construction cycle. The
// composition root calls it once after both services exist. A nil argument
// disables the active-session guard (used only in tests).
func (s *Service) SetSessionActivity(sessions SessionActivity) {
	s.sessions = sessions
}

// SetSelectionCollaborators wires the catalog and licensing modules used to
// validate a film selection. They are setters for the same reason as
// SetSessionActivity: the composition root builds cinemaroom before the other
// modules. A nil argument leaves the corresponding rule unapplied (used only in
// tests).
func (s *Service) SetSelectionCollaborators(catalog Catalog, licensing Licensing) {
	s.catalog = catalog
	s.licensing = licensing
}

// CreateRoom creates a room owned by ownerID. The owner is added as a member
// with RoleOwner in the same transaction, so the room is never left without an
// owner. The name is trimmed and validated; an empty or too long name returns
// ErrInvalidName.
func (s *Service) CreateRoom(ctx context.Context, ownerID, name string) (Room, error) {
	normalized, err := validateName(name)
	if err != nil {
		return Room{}, err
	}
	return s.store.createRoomWithOwner(ctx, normalized, ownerID)
}

// ListRooms returns every room ownerID is a member of, with the caller's role.
// An account with no rooms receives an empty, non-nil slice.
func (s *Service) ListRooms(ctx context.Context, accountID string) ([]RoomSummary, error) {
	rooms, err := s.store.listRoomsForAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if rooms == nil {
		rooms = []RoomSummary{}
	}
	return rooms, nil
}

// GetRoom returns a room and its members, but only when accountID is a member.
// A non-member (or a missing room) receives ErrNotFound, so room existence is
// not disclosed to outsiders.
func (s *Service) GetRoom(ctx context.Context, accountID, roomID string) (RoomDetails, error) {
	room, _, err := s.store.getRoomForMember(ctx, roomID, accountID)
	if err != nil {
		if errors.Is(err, errRoomNotFound) {
			return RoomDetails{}, ErrNotFound
		}
		return RoomDetails{}, err
	}

	members, err := s.store.listMembers(ctx, roomID)
	if err != nil {
		return RoomDetails{}, err
	}
	if members == nil {
		members = []Member{}
	}
	return RoomDetails{Room: room, Members: members}, nil
}

// CreateInvite creates an invitation to a room. Only the owner may do so; a
// non-member receives ErrNotFound and a non-owner member receives ErrForbidden.
// The raw code is generated with crypto/rand, returned exactly once and never
// stored: the database keeps only its hash.
func (s *Service) CreateInvite(ctx context.Context, accountID, roomID string) (CreatedInvite, error) {
	_, role, err := s.store.getRoomForMember(ctx, roomID, accountID)
	if err != nil {
		if errors.Is(err, errRoomNotFound) {
			return CreatedInvite{}, ErrNotFound
		}
		return CreatedInvite{}, err
	}
	if role != RoleOwner {
		return CreatedInvite{}, ErrForbidden
	}

	code, codeHash, err := newInviteCode()
	if err != nil {
		return CreatedInvite{}, err
	}
	expiresAt := time.Now().Add(s.inviteTTL)

	inv, err := s.store.createInvite(ctx, roomID, accountID, codeHash, expiresAt)
	if err != nil {
		return CreatedInvite{}, err
	}
	return CreatedInvite{Invite: inv, Code: code}, nil
}

// JoinByInvite adds accountID to the room referenced by the invite code as a
// regular member. An unknown, expired or revoked code returns ErrInvalidInvite.
// Joining a room one already belongs to is not an error and does not duplicate
// the membership; the caller keeps their existing role. It returns the joined
// room and whether a new membership was created.
func (s *Service) JoinByInvite(ctx context.Context, accountID, code string) (Room, bool, error) {
	room, _, created, err := s.store.joinByInvite(ctx, hashInviteCode(code), accountID)
	if err != nil {
		if errors.Is(err, errInviteNotFound) {
			return Room{}, false, ErrInvalidInvite
		}
		return Room{}, false, err
	}
	return room, created, nil
}

// LeaveRoom removes accountID from a room. The owner cannot leave
// (ErrOwnerCannotLeave). Leaving a room one is not a member of is idempotent
// and succeeds without error.
func (s *Service) LeaveRoom(ctx context.Context, accountID, roomID string) error {
	err := s.store.leaveRoom(ctx, roomID, accountID)
	if err == nil {
		return nil
	}
	if errors.Is(err, errMemberNotFound) {
		// Already not a member: treat a repeated leave as success.
		return nil
	}
	if errors.Is(err, errOwnerCannotLeave) {
		return ErrOwnerCannotLeave
	}
	return err
}

// SetSelection sets or clears the room's current film selection. The room owner
// and any film manager may do so (the owner delegates the selection right to the
// film manager). The content, when supplied, must exist and be published in the
// catalog and, unless the permissive prototype mode is on, the licensing check
// must allow shared viewing; otherwise the selection is refused. The selection
// cannot be changed while the room has a viewing session in progress, so the
// running session and the selection stay consistent. A nil or empty contentID
// clears the selection; clearing is always allowed to a caller who may select.
//
// When a selection is set, a content_selected event is published on the room's
// realtime channel in the same transaction as the change.
func (s *Service) SetSelection(ctx context.Context, accountID, roomID string, contentID *string) (Room, error) {
	if !isUUID(roomID) {
		return Room{}, ErrNotFound
	}

	// Authorize before validating the content: a non-member must not learn
	// whether a room or a content entry exists, and a member without the
	// selection right must not be able to probe the catalog through this
	// endpoint. The store re-checks the membership and role atomically when it
	// writes, so this read is only an early, indistinguishable refusal.
	if _, role, err := s.store.getRoomForMember(ctx, roomID, accountID); err != nil {
		if errors.Is(err, errRoomNotFound) {
			return Room{}, ErrNotFound
		}
		return Room{}, err
	} else if !canSelectFilm(role) {
		return Room{}, ErrForbidden
	}

	// Normalise the requested content id: an empty string means "clear".
	var normalized *string
	if contentID != nil && strings.TrimSpace(*contentID) != "" {
		id := strings.TrimSpace(*contentID)
		if !isUUID(id) {
			return Room{}, ErrContentUnavailable
		}
		normalized = &id
	}

	// A running viewing session freezes the room's selection, including
	// clearing it: the selection and the session must stay consistent, so the
	// selection may only change when no session is in progress. This check is
	// therefore made for both setting and clearing.
	if s.sessions != nil {
		active, err := s.sessions.HasActiveSession(ctx, roomID)
		if err != nil {
			return Room{}, fmt.Errorf("check active session: %w", err)
		}
		if active {
			return Room{}, ErrSessionActive
		}
	}

	if normalized != nil {
		// The content must exist and be published. This check is never
		// disabled, even in the permissive prototype mode: hidden content must
		// stay unselectable.
		if s.catalog != nil {
			if _, err := s.catalog.GetContent(ctx, *normalized); err != nil {
				if errors.Is(err, catalog.ErrNotFound) {
					return Room{}, ErrContentUnavailable
				}
				return Room{}, fmt.Errorf("get content: %w", err)
			}
		}
		// Unless the permissive prototype mode is on, the licence must allow
		// shared viewing of the selected content. The check is the licensing
		// module's own; a denial is reported as unavailable rather than guessed
		// at. In the prototype mode selection is allowed without a licence; the
		// session-level check then also defers (see viewing), so the two agree.
		if s.licensing != nil && !s.deferLicensingChecks {
			decision, err := s.licensing.CheckAvailabilityAnyTerritory(ctx, licensing.CheckRequest{
				ContentID: *normalized,
				At:        s.clock().UTC(),
				// A selection-level check is territory-agnostic: the concrete
				// session performs its own territory-specific check at
				// creation, which stays authoritative.
				ViewerCount: 1,
			})
			if err != nil {
				if errors.Is(err, licensing.ErrInvalidInput) {
					return Room{}, ErrContentUnavailable
				}
				return Room{}, fmt.Errorf("check availability: %w", err)
			}
			if !decision.Allowed {
				return Room{}, ErrLicenseUnavailable
			}
		}
	}

	room, err := s.store.setSelection(ctx, roomID, accountID, normalized)
	if err != nil {
		if errors.Is(err, errRoomNotFound) {
			return Room{}, ErrNotFound
		}
		if errors.Is(err, errForbidden) {
			return Room{}, ErrForbidden
		}
		return Room{}, err
	}
	return room, nil
}

// canSelectFilm reports whether a member role may set the room's film selection:
// the owner always, and a film manager while no session is active. A regular
// member may not.
func canSelectFilm(role Role) bool {
	return role == RoleOwner || role == RoleFilmManager
}

// SetFilmManager makes accountID the film manager of a room. Only the owner may
// call it; the target must be a member and must not be the owner. At most one
// film manager exists per room, so any previous holder is demoted to a regular
// member in the same transaction. A room_role_changed event is published on the
// room's realtime channel in the same transaction as the change.
func (s *Service) SetFilmManager(ctx context.Context, actorID, roomID, accountID string) (Member, error) {
	if !isUUID(roomID) || !isUUID(accountID) {
		return Member{}, ErrNotFound
	}
	member, err := s.store.setMemberRole(ctx, roomID, actorID, accountID, RoleFilmManager)
	if err != nil {
		if errors.Is(err, errRoomNotFound) {
			return Member{}, ErrNotFound
		}
		if errors.Is(err, errForbidden) {
			return Member{}, ErrForbidden
		}
		if errors.Is(err, errMemberNotFound) {
			return Member{}, ErrMemberNotFound
		}
		if errors.Is(err, errNotDelegatable) {
			return Member{}, ErrNotDelegatable
		}
		return Member{}, err
	}
	return member, nil
}

// RevokeFilmManager returns a film manager to a regular member. Only the owner
// may call it; the target must be a member. Revoking a member who is not the
// film manager is a no-op that simply keeps them a regular member.
func (s *Service) RevokeFilmManager(ctx context.Context, actorID, roomID, accountID string) (Member, error) {
	if !isUUID(roomID) || !isUUID(accountID) {
		return Member{}, ErrNotFound
	}
	member, err := s.store.setMemberRole(ctx, roomID, actorID, accountID, RoleMember)
	if err != nil {
		if errors.Is(err, errRoomNotFound) {
			return Member{}, ErrNotFound
		}
		if errors.Is(err, errForbidden) {
			return Member{}, ErrForbidden
		}
		if errors.Is(err, errMemberNotFound) {
			return Member{}, ErrMemberNotFound
		}
		if errors.Is(err, errNotDelegatable) {
			return Member{}, ErrNotDelegatable
		}
		return Member{}, err
	}
	return member, nil
}
