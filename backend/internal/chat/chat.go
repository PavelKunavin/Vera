// Package chat implements the Vera chat module: the persistent, text-only
// message history of a cinema room.
//
// Chat belongs to the cinema room, not to a viewing session. A room may host
// any number of viewing sessions over its life, and the conversation is shared
// across all of them, so ending or cancelling a session never removes a
// message and no session id is ever stored here. This module is deliberately
// NOT a realtime delivery system: it owns the stored history and the rules for
// sending and reading it, and works purely over REST and PostgreSQL. Realtime
// transport is a separate, later module that will read new messages through a
// public contract rather than this module's tables.
//
// The module owns the chat_messages table. It cooperates with the other
// modules entirely through their public interfaces:
//
//   - cinemaroom: a message may only be sent to, and a history only read from,
//     a room the caller is a member of; a missing room and non-membership are
//     indistinguishable, matching cinemaroom's own behaviour;
//   - identity: the sender is the authenticated account supplied by the
//     identity module's HTTP adapter, never a field the client controls.
//
// The module never writes another module's tables and never duplicates their
// business rules. A room is referenced as a plain uuid and validated through
// cinemaroom's public interface, because cinemaroom owns its tables.
package chat

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Message is a chat message in a cinema room. Messages are permanent and
// immutable in the first version: they are never edited or deleted, so their
// identity, sender, content and creation time never change.
type Message struct {
	ID string

	// RoomID is the cinema room the message belongs to. It references the
	// cinemaroom module by id only.
	RoomID string

	// SenderID is the account that sent the message. It comes from the
	// authenticated context, never from the request body.
	SenderID string

	// ClientMessageID is the client-generated idempotency key of the send. It
	// is unique per (room, sender), so a retried send returns the same message
	// instead of creating a duplicate.
	ClientMessageID string

	// Content is the message text, stored exactly as sent.
	Content string

	// CreatedAt is assigned by PostgreSQL, not by the client.
	CreatedAt time.Time
}

// SendParams describes a message to send. The sender is supplied by trusted
// internal context (the authenticated account), never parsed from an untrusted
// field by this module.
type SendParams struct {
	// RoomID is the cinema room to post to. The sender must be a member of it.
	RoomID string

	// ClientMessageID is the client-generated idempotency key. It must be a
	// well-formed UUID and is required: it is what makes a retried send safe.
	ClientMessageID string

	// Content is the message text. It must contain at least one non-whitespace
	// character and is bounded in characters, not bytes.
	Content string
}

// HistoryParams describes a request for one page of a room's history. The
// caller is supplied by trusted internal context.
type HistoryParams struct {
	// RoomID is the cinema room to read. The caller must be a member of it.
	RoomID string

	// Before is an opaque cursor: when set, the page contains the messages
	// immediately older than the message the cursor points at. An empty cursor
	// returns the newest page.
	Before string

	// Limit is the maximum number of messages to return. Zero means "use the
	// configured default".
	Limit int
}

// HistoryPage is one page of a room's history. Messages are returned in
// chronological order (oldest first) within the page: a mobile client can
// append them above what it already shows. NextCursor points at the oldest
// message of this page, so passing it back fetches the next, older page and
// never skips or duplicates a message when new ones arrive.
type HistoryPage struct {
	Messages   []Message
	NextCursor string
	HasMore    bool
}

// Config holds the tunable chat settings. Zero values fall back to the
// documented defaults in NewService.
type Config struct {
	// DefaultPageSize is the page size used when a history request omits the
	// limit.
	DefaultPageSize int

	// MaxPageSize is the largest page size a single history request may ask
	// for.
	MaxPageSize int
}

// Page size bounds. DefaultPageSize is used when a caller does not specify a
// limit; MaxPageSize caps how much a single request can ask for.
const (
	DefaultPageSize = 50
	MaxPageSize     = 100
)

// maxMessageLength bounds a message's length in characters (Unicode code
// points), not bytes, so a short message in a non-Latin script is not rejected
// for its byte size. It matches the database CHECK constraint so validation
// and storage agree.
const maxMessageLength = 2000

// cursor is a stable position in a room's history: a (created_at, id) pair.
// The id breaks ties when several messages share a timestamp, and both are
// immutable, so a cursor never drifts.
type cursor struct {
	createdAt time.Time
	id        string
}

// encodeCursor renders a cursor as an opaque, URL-safe token. The timestamp is
// kept in microseconds, matching PostgreSQL's timestamptz resolution, so a
// round trip is exact.
func encodeCursor(c cursor) string {
	raw := strconv.FormatInt(c.createdAt.UTC().UnixMicro(), 10) + ":" + c.id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeCursor parses a token produced by encodeCursor. A malformed token is
// rejected so a bad cursor is a client error, not a database one.
func decodeCursor(token string) (cursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return cursor{}, fmt.Errorf("decode cursor: %w", err)
	}
	microsStr, id, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return cursor{}, fmt.Errorf("decode cursor: missing separator")
	}
	micros, err := strconv.ParseInt(microsStr, 10, 64)
	if err != nil {
		return cursor{}, fmt.Errorf("decode cursor: bad timestamp: %w", err)
	}
	if !isUUID(id) {
		return cursor{}, fmt.Errorf("decode cursor: bad id")
	}
	return cursor{createdAt: time.UnixMicro(micros).UTC(), id: id}, nil
}
