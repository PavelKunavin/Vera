package realtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// CinemaRooms is the subset of the cinemaroom module realtime needs to decide
// whether an account may subscribe to a room channel. It is defined here (at
// the consumer), so realtime depends on behaviour and can be tested with a
// fake. GetRoom both confirms the room exists and confirms the account is a
// member: a non-member receives cinemaroom.ErrNotFound.
type CinemaRooms interface {
	GetRoom(ctx context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error)
}

// ViewingSessions is the subset of the viewing module realtime needs to decide
// whether an account may subscribe to a session channel. GetSession already
// encodes the access rule (organiser or member of the session's room) and maps
// a denied caller to viewing.ErrNotFound, so realtime does not duplicate any
// viewing business logic.
type ViewingSessions interface {
	GetSession(ctx context.Context, accountID, sessionID string) (viewing.SessionDetails, error)
}

// AccessChecker decides whether an account may subscribe to a channel. It is an
// interface so the gateway can be tested with a fake and so the access rules
// stay explicit.
type AccessChecker interface {
	CanSubscribe(ctx context.Context, accountID string, channel Channel) error
}

// ModuleAccess implements AccessChecker through the public interfaces of the
// cinemaroom and viewing modules. It never reads their tables and never
// duplicates their rules: a room subscription is allowed exactly when
// cinemaroom says the account is a member, and a session subscription exactly
// when viewing says the account may see the session.
type ModuleAccess struct {
	rooms    CinemaRooms
	sessions ViewingSessions
}

// NewModuleAccess builds the access checker on top of the collaborating modules.
func NewModuleAccess(rooms CinemaRooms, sessions ViewingSessions) *ModuleAccess {
	return &ModuleAccess{rooms: rooms, sessions: sessions}
}

// CanSubscribe reports whether accountID may subscribe to channel. Both a
// missing resource and a denied caller become ErrAccessDenied, so the gateway
// cannot leak whether a room or session exists.
func (a *ModuleAccess) CanSubscribe(ctx context.Context, accountID string, channel Channel) error {
	switch channel.Kind {
	case ChannelRoom:
		_, err := a.rooms.GetRoom(ctx, accountID, channel.ID)
		return classify(err, cinemaroom.ErrNotFound, "get room")
	case ChannelSession:
		_, err := a.sessions.GetSession(ctx, accountID, channel.ID)
		return classify(err, viewing.ErrNotFound, "get session")
	default:
		return ErrInvalidChannel
	}
}

// classify maps a module error to a realtime error: the module's own
// "not found" sentinel (which also covers "not permitted") becomes
// ErrAccessDenied, and any other error is wrapped and surfaced as an internal
// failure.
func classify(err, notFound error, op string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, notFound) {
		return ErrAccessDenied
	}
	return fmt.Errorf("%s: %w", op, err)
}
