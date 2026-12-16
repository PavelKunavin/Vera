// Package cinemaroom implements the Vera cinema room module: persistent rooms,
// their members and invite links.
//
// A cinema room is a durable space owned by an account. Joining happens either
// by invitation (a cryptographically random code whose hash is stored) or
// implicitly, as the room's owner becomes its first member. Viewing sessions,
// chat and playback are separate modules and are deliberately not implemented
// here.
//
// The module owns the cinema_rooms, cinema_room_members and
// cinema_room_invites tables. It references identity's accounts table only
// through foreign keys and never writes to identity tables; the authenticated
// account id is supplied by the caller (the identity module's HTTP adapter).
package cinemaroom

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Role is a member's role inside a cinema room. Three roles exist in the
// current version: the owner, a regular member, and a film manager the owner
// may delegate the film selection to.
type Role string

const (
	// RoleOwner is the account that created the room. It may manage invites,
	// assign and revoke the film manager, and, for now, cannot leave the room.
	RoleOwner Role = "owner"

	// RoleMember is a regular participant. It can view the room and leave it.
	RoleMember Role = "member"

	// RoleFilmManager is a member the owner has delegated the right to choose
	// the room's film to. It is a narrow delegation: a film manager may set the
	// room's selection (while no session is active) but cannot create invites,
	// assign roles, or start, end or cancel a viewing session, and gets no
	// playback control. The owner keeps full control.
	RoleFilmManager Role = "film_manager"
)

// Sentinel errors returned by the Service. HTTP handlers map them to stable
// status codes. ErrNotFound deliberately covers both "no such room" and "you
// are not a member", so a non-member cannot learn that a room exists.
var (
	// ErrInvalidName is returned when a room name is empty after trimming or
	// exceeds the maximum length.
	ErrInvalidName = errors.New("cinemaroom: invalid room name")

	// ErrNotFound is returned when a room does not exist or the caller is not
	// a member of it.
	ErrNotFound = errors.New("cinemaroom: room not found")

	// ErrForbidden is returned when the caller is a member but lacks the role
	// required for the operation (for example, creating an invite).
	ErrForbidden = errors.New("cinemaroom: operation not permitted")

	// ErrInvalidInvite is returned for an unknown, expired or revoked invite
	// code.
	ErrInvalidInvite = errors.New("cinemaroom: invalid or expired invite")

	// ErrOwnerCannotLeave is returned when the owner tries to leave; ownership
	// transfer is not implemented yet, so an owner always keeps the room.
	ErrOwnerCannotLeave = errors.New("cinemaroom: owner cannot leave the room")

	// ErrContentUnavailable is returned when a room's film selection references
	// content that does not exist or is not published in the catalog.
	ErrContentUnavailable = errors.New("cinemaroom: selected content is not available")

	// ErrLicenseUnavailable is returned when a room's film selection references
	// content that the licensing module does not currently allow for shared
	// viewing.
	ErrLicenseUnavailable = errors.New("cinemaroom: selected content is not licensed for viewing")

	// ErrSessionActive is returned when the selection cannot be changed because
	// the room has a viewing session in progress. The selection and the running
	// session must stay consistent, so it is frozen until the session ends.
	ErrSessionActive = errors.New("cinemaroom: the room has an active viewing session")

	// ErrMemberNotFound is returned by the film-manager operations when the
	// target account is not a member of the room (or the room does not exist),
	// so a caller cannot learn which of the two it was.
	ErrMemberNotFound = errors.New("cinemaroom: account is not a member of the room")

	// ErrNotDelegatable is returned when the owner tries to make an account the
	// film manager and that account is the owner: the owner already holds full
	// control, so delegating to them is meaningless and refused.
	ErrNotDelegatable = errors.New("cinemaroom: role cannot be delegated to that member")
)

// Internal errors used to translate database results. They are wrapped, never
// returned to clients, and never leak through the public API.
var (
	errRoomNotFound     = errors.New("cinemaroom: room row not found")
	errMemberNotFound   = errors.New("cinemaroom: membership not found")
	errInviteNotFound   = errors.New("cinemaroom: invite row not found")
	errOwnerCannotLeave = errors.New("cinemaroom: owner cannot leave")
	errForbidden        = errors.New("cinemaroom: operation not permitted")
	errNotDelegatable   = errors.New("cinemaroom: target member cannot receive this role")
)

// Room is a cinema room.
type Room struct {
	ID        string
	Name      string
	OwnerID   string
	CreatedAt time.Time

	// SelectedContentID is the catalog entry the room is currently about, or
	// nil when nothing is selected. It references the catalog module by id
	// only; the catalog owns its table.
	SelectedContentID *string
	// SelectionVersion is a room-state counter bumped on every change of the
	// selection (including clearing it). It is separate from any outbox cursor,
	// chat sequence or playback revision, so a client can tell a stale
	// selection from the current one after a reconnect.
	SelectionVersion int64
	// SelectedAt is when the selection was last changed, or nil when nothing is
	// selected.
	SelectedAt *time.Time
}

// Member is a room member as seen in a room's participant list.
type Member struct {
	AccountID string
	Role      Role
	CreatedAt time.Time
}

// RoomSummary is a room plus the caller's role in it, as returned by the
// room list.
type RoomSummary struct {
	Room
	Role Role
}

// RoomDetails is a room together with its members.
type RoomDetails struct {
	Room
	Members []Member
}

// Invite is a stored invitation. It never carries the invite code: only the
// hash is persisted.
type Invite struct {
	ID        string
	RoomID    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// CreatedInvite is the result of creating an invite: the stored invite plus
// the raw code, which is returned to the creator exactly once.
type CreatedInvite struct {
	Invite
	Code string
}

// Config holds the tunable cinema room settings. Zero values fall back to
// defaults in NewService.
type Config struct {
	// InviteTTL is how long a newly created invite remains valid.
	InviteTTL time.Duration

	// Clock returns the current time. A nil Clock uses time.Now. It is the
	// single source of "now" for the module, so a licence pre-check is
	// deterministic in tests.
	Clock func() time.Time

	// Catalog and Licensing are the collaborators used to validate a room's
	// film selection. Each is optional: when unset, the corresponding selection
	// rule is not applied, so a unit test can exercise selection without those
	// modules. Prefer the SetSelectionCollaborators setter in the composition
	// root.
	Catalog   Catalog
	Licensing Licensing

	// DeferLicensingChecks disables the licensing gate on film selection: a
	// film that exists and is published may be selected even without a licence.
	// It is a development/test aid (see the platform config's Licensing
	// setting) and must be false in production. The catalog publication check
	// and all membership rules are unaffected.
	DeferLicensingChecks bool
}

// SessionActivity reports whether a cinema room has a viewing session in
// progress. It is defined here (at the consumer) so cinemaroom depends on
// behaviour rather than the viewing module's concrete type, and can be tested
// with a fake. It is satisfied by the viewing module's Service, so there is one
// source of truth for "is a session running".
type SessionActivity interface {
	HasActiveSession(ctx context.Context, roomID string) (bool, error)
}

// DefaultInviteTTL is the default invite lifetime: seven days.
const DefaultInviteTTL = 7 * 24 * time.Hour

// maxRoomNameLength bounds room names; it matches the database CHECK
// constraint so validation and storage agree.
const maxRoomNameLength = 100

// normalizeName trims surrounding whitespace, so a name of only spaces is
// treated as empty.
func normalizeName(name string) string {
	return strings.TrimSpace(name)
}

// validateName trims and validates a room name, returning the normalised value.
func validateName(name string) (string, error) {
	trimmed := normalizeName(name)
	if trimmed == "" {
		return "", ErrInvalidName
	}
	if len([]rune(trimmed)) > maxRoomNameLength {
		return "", ErrInvalidName
	}
	return trimmed, nil
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach PostgreSQL, so a
// malformed id is treated as "not found" rather than a database error. It
// intentionally does not validate the version or variant nibbles: the goal is
// shape validation, and the module adds no dependency for this.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHexDigit(c) {
				return false
			}
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'f') ||
		(c >= 'A' && c <= 'F')
}
