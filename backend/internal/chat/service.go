package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
)

// CinemaRooms is the subset of the cinemaroom module the chat service needs.
// It is defined here (at the consumer) so the service depends on behaviour
// rather than a concrete type, and so it can be tested with a fake. GetRoom
// both confirms the room exists and confirms the caller is a member of it: a
// non-member receives cinemaroom.ErrNotFound, exactly as for a missing room.
type CinemaRooms interface {
	GetRoom(ctx context.Context, accountID, roomID string) (cinemaroom.RoomDetails, error)
}

// Service implements the chat use cases: sending a message to a cinema room and
// reading a room's message history. Its dependencies are injected explicitly
// and it holds no global state.
type Service struct {
	store           *store
	rooms           CinemaRooms
	logger          *slog.Logger
	defaultPageSize int
	maxPageSize     int
}

// NewService builds the chat service on top of the given pool and the
// collaborating cinemaroom module. Zero Config fields fall back to the
// documented defaults.
func NewService(pool *pgxpool.Pool, rooms CinemaRooms, cfg Config, logger *slog.Logger) *Service {
	if cfg.DefaultPageSize <= 0 {
		cfg.DefaultPageSize = DefaultPageSize
	}
	if cfg.MaxPageSize <= 0 {
		cfg.MaxPageSize = MaxPageSize
	}
	if cfg.DefaultPageSize > cfg.MaxPageSize {
		cfg.DefaultPageSize = cfg.MaxPageSize
	}
	return &Service{
		store:           newStore(pool),
		rooms:           rooms,
		logger:          logger,
		defaultPageSize: cfg.DefaultPageSize,
		maxPageSize:     cfg.MaxPageSize,
	}
}

// Send posts a message to a cinema room the sender is a member of.
//
// The sender is trusted internal context (the authenticated account), never a
// field the client controls, so a caller cannot post as another account. The
// room must exist and the sender must be a member: a non-member (or a missing
// room) receives ErrNotFound. The content must be valid UTF-8 with at least one
// non-whitespace character and within the character limit. The client message
// id is a required UUID idempotency key: a retried send with the same key and
// the same content returns the original message with Replayed set, while the
// same key with different content returns ErrIdempotencyConflict. The creation
// time is assigned by the database, never by the client.
func (s *Service) Send(ctx context.Context, senderID string, p SendParams) (SendResult, error) {
	if !isUUID(p.RoomID) {
		return SendResult{}, ErrNotFound
	}
	if !isUUID(p.ClientMessageID) {
		return SendResult{}, ErrInvalidInput
	}
	content, err := validateContent(p.Content)
	if err != nil {
		return SendResult{}, err
	}

	// The sender must be a member of the room. A non-member (or a missing
	// room) is reported as not found, so room existence is not disclosed.
	if err := s.requireMember(ctx, senderID, p.RoomID); err != nil {
		return SendResult{}, err
	}

	msg, replayed, err := s.store.insertMessage(ctx, p.RoomID, senderID, p.ClientMessageID, content)
	if err != nil {
		if errors.Is(err, errIdempotencyClash) {
			return SendResult{}, ErrIdempotencyConflict
		}
		return SendResult{}, err
	}
	return SendResult{Message: msg, Replayed: replayed}, nil
}

// SendResult is the outcome of a send: the stored message and whether it was a
// replay of an earlier send with the same idempotency key.
type SendResult struct {
	Message  Message
	Replayed bool
}

// History returns one page of a room's message history. Only members of the
// room may read it; a non-member (or a missing room) receives ErrNotFound, so
// history of someone else's room is never disclosed. Messages are returned
// oldest first within the page and NextCursor points at the oldest message of
// the page, so a client can page backwards through history without skipping or
// duplicating messages when new ones arrive.
func (s *Service) History(ctx context.Context, accountID string, p HistoryParams) (HistoryPage, error) {
	if !isUUID(p.RoomID) {
		return HistoryPage{}, ErrNotFound
	}
	page, err := s.resolvePage(p.Limit)
	if err != nil {
		return HistoryPage{}, err
	}

	var before *cursor
	if p.Before != "" {
		c, err := decodeCursor(p.Before)
		if err != nil {
			return HistoryPage{}, ErrInvalidInput
		}
		before = &c
	}

	if err := s.requireMember(ctx, accountID, p.RoomID); err != nil {
		return HistoryPage{}, err
	}

	// Fetch one extra row to learn whether an older page exists.
	rows, err := s.store.listHistory(ctx, p.RoomID, before, page)
	if err != nil {
		return HistoryPage{}, err
	}

	hasMore := len(rows) > page
	if hasMore {
		rows = rows[:page]
	}

	// The query returns newest first; reverse to chronological order so a
	// client can append the page above what it already shows.
	messages := make([]Message, len(rows))
	for i, m := range rows {
		messages[len(rows)-1-i] = m
	}

	out := HistoryPage{Messages: messages, HasMore: hasMore}
	if hasMore && len(messages) > 0 {
		oldest := messages[0]
		out.NextCursor = encodeCursor(cursor{createdAt: oldest.CreatedAt, id: oldest.ID})
	}
	return out, nil
}

// requireMember reports whether accountID is a member of roomID through
// cinemaroom's public interface, mapping both a missing room and
// non-membership to ErrNotFound so neither is disclosed.
func (s *Service) requireMember(ctx context.Context, accountID, roomID string) error {
	_, err := s.rooms.GetRoom(ctx, accountID, roomID)
	if err == nil {
		return nil
	}
	if errors.Is(err, cinemaroom.ErrNotFound) {
		return ErrNotFound
	}
	return fmt.Errorf("get room: %w", err)
}

// resolvePage validates a requested limit and fills in the default page size. A
// limit of zero means "use the default"; a negative limit or one above the
// configured maximum is ErrInvalidInput.
func (s *Service) resolvePage(limit int) (int, error) {
	if limit < 0 {
		return 0, ErrInvalidInput
	}
	if limit == 0 {
		return s.defaultPageSize, nil
	}
	if limit > s.maxPageSize {
		return 0, ErrInvalidInput
	}
	return limit, nil
}
