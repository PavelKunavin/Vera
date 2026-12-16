// Package realtime implements the Vera realtime transport: WebSocket
// connections, channel subscriptions and delivery of events to connected
// clients.
//
// Realtime is a transport module. It owns connections and subscriptions, and it
// delivers events that other modules have already recorded; it does not own any
// business rule and never reads a business module's tables. It cooperates with
// the other modules entirely through their public interfaces:
//
//   - identity: a connection is authenticated once, at upgrade, with the same
//     bearer token and the same Service as the REST API;
//   - cinemaroom: a client may subscribe to a room channel only if it is an
//     active member of that room (checked through cinemaroom's public
//     interface);
//   - viewing: a client may subscribe to a session channel only if it may see
//     that session (checked through viewing's public interface, which already
//     encodes the organiser/room-member rule);
//   - platform/outbox: committed business events are read from the
//     transactional outbox, which is written by the owning modules in the same
//     transaction as their business change.
//
// Realtime never publishes to or reads business tables, and it never puts
// business logic in the WebSocket gateway: a subscription is a technical
// signal, not a replacement for a module's own membership rules. There are no
// cyclic dependencies: realtime depends on cinemaroom and viewing, and neither
// depends on realtime.
//
// Delivery is best-effort and at-least-once in spirit, never exactly-once: an
// event carries a stable id so a client can discard a duplicate, and history is
// served by the owning module's REST API, not by replay here.
package realtime

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Protocol message types.
const (
	// Inbound (client to server).
	clientSubscribe   = "subscribe"
	clientUnsubscribe = "unsubscribe"

	// Outbound (server to client).
	serverConnected = "connected"
	serverAck       = "ack"
	serverEvent     = "event"
	serverError     = "error"
)

// Wire error codes sent in an "error" frame. They are stable strings a client
// can switch on.
const (
	codeInvalidJSON          = "invalid_json"
	codeInvalidType          = "invalid_type"
	codeInvalidChannel       = "invalid_channel"
	codeNotFound             = "not_found"
	codeRateLimited          = "rate_limited"
	codeTooManySubscriptions = "too_many_subscriptions"
	codeInternalError        = "internal_error"
)

// Sentinel errors returned by the subscription access checks. They are mapped
// to a stable wire error code; the specific cause is never disclosed, so a
// client cannot learn whether a room or session exists.
var (
	// ErrAccessDenied is returned when the caller is not allowed to subscribe
	// to a channel: either it does not exist or the caller is not a member.
	ErrAccessDenied = errors.New("realtime: channel access denied")

	// ErrInvalidChannel is returned for a malformed channel name.
	ErrInvalidChannel = errors.New("realtime: invalid channel")

	// errTooManySubscriptions is returned internally when a connection exceeds
	// its subscription limit; it is mapped to the too_many_subscriptions wire
	// error code.
	errTooManySubscriptions = errors.New("realtime: too many subscriptions")
)

// ChannelKind is the type of a subscription channel.
type ChannelKind string

const (
	// ChannelRoom is a cinema room channel: "room:{room_id}".
	ChannelRoom ChannelKind = "room"

	// ChannelSession is a viewing session channel: "session:{session_id}".
	ChannelSession ChannelKind = "session"
)

// Channel is a parsed subscription channel.
type Channel struct {
	Kind ChannelKind
	ID   string
}

// String renders the channel in its wire form, "kind:id".
func (c Channel) String() string {
	return string(c.Kind) + ":" + c.ID
}

// ParseChannel parses a wire channel name of the form "room:{uuid}" or
// "session:{uuid}". Anything else, including an unknown kind or a malformed id,
// is ErrInvalidChannel, so a client-supplied name is never trusted blindly.
func ParseChannel(s string) (Channel, error) {
	kind, id, ok := strings.Cut(s, ":")
	if !ok {
		return Channel{}, ErrInvalidChannel
	}
	if !isUUID(id) {
		return Channel{}, ErrInvalidChannel
	}
	switch ChannelKind(kind) {
	case ChannelRoom:
		return Channel{Kind: ChannelRoom, ID: id}, nil
	case ChannelSession:
		return Channel{Kind: ChannelSession, ID: id}, nil
	default:
		return Channel{}, ErrInvalidChannel
	}
}

// Event is the payload delivered to a subscribed client. It carries a stable id
// for client-side de-duplication, the event type, the channel it belongs to,
// its creation time and the opaque JSON body.
type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Channel   string          `json:"channel"`
	CreatedAt time.Time       `json:"createdAt"`
	Payload   json.RawMessage `json:"payload"`
}

// clientMessage is an inbound control frame.
type clientMessage struct {
	Type      string `json:"type"`
	Channel   string `json:"channel"`
	RequestID string `json:"requestId,omitempty"`
}

// connectedMessage is the server's acknowledgement that a connection is live.
type connectedMessage struct {
	Type         string `json:"type"`
	ConnectionID string `json:"connectionId"`
}

// ackMessage acknowledges a subscribe or unsubscribe control frame.
type ackMessage struct {
	Type      string `json:"type"`
	Action    string `json:"action"`
	Channel   string `json:"channel"`
	RequestID string `json:"requestId,omitempty"`
}

// eventMessage wraps a delivered event.
type eventMessage struct {
	Type  string `json:"type"`
	Event Event  `json:"event"`
}

// errorMessage reports a protocol or access error.
type errorMessage struct {
	Type  string    `json:"type"`
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestId,omitempty"`
}

// Config holds the tunable realtime settings. Zero values fall back to the
// documented defaults in Server construction.
type Config struct {
	// WriteQueueSize is the number of outbound frames buffered per connection.
	// A client that cannot keep up is disconnected rather than allowed to block
	// others.
	WriteQueueSize int

	// MaxInboundBytes bounds the size of a single inbound frame. Control frames
	// are tiny, so this is deliberately small.
	MaxInboundBytes int64

	// PingInterval is how often the server pings an idle connection to confirm
	// the peer is still responsive.
	PingInterval time.Duration

	// ControlRatePerSecond and ControlBurst bound how many control frames a
	// connection may send, using a token bucket, so a connection cannot be used
	// for a trivial flood.
	ControlRatePerSecond float64
	ControlBurst         int

	// ReconcileInterval is how often the delivery loop re-reads the outbox even
	// without a notification, so a missed notification cannot stall delivery.
	ReconcileInterval time.Duration

	// MaxSubscriptionsPerConnection bounds how many channels one connection may
	// subscribe to.
	MaxSubscriptionsPerConnection int
}

// Defaults applied when a Config field is left at its zero value.
const (
	DefaultWriteQueueSize                = 64
	DefaultMaxInboundBytes         int64 = 4 * 1024
	DefaultPingInterval                  = 30 * time.Second
	DefaultControlRatePerSecond          = 5
	DefaultControlBurst                  = 10
	DefaultReconcileInterval             = 5 * time.Second
	DefaultMaxSubscriptionsPerConn       = 100
)

// pongTimeout bounds how long a ping waits for a pong before the connection is
// considered dead. It is intentionally not a config knob.
const pongTimeout = 15 * time.Second

// normalize fills zero Config fields with their defaults and clamps a default
// that exceeds a maximum.
func (c Config) normalize() Config {
	if c.WriteQueueSize <= 0 {
		c.WriteQueueSize = DefaultWriteQueueSize
	}
	if c.MaxInboundBytes <= 0 {
		c.MaxInboundBytes = DefaultMaxInboundBytes
	}
	if c.PingInterval <= 0 {
		c.PingInterval = DefaultPingInterval
	}
	if c.ControlRatePerSecond <= 0 {
		c.ControlRatePerSecond = DefaultControlRatePerSecond
	}
	if c.ControlBurst <= 0 {
		c.ControlBurst = DefaultControlBurst
	}
	if c.ReconcileInterval <= 0 {
		c.ReconcileInterval = DefaultReconcileInterval
	}
	if c.MaxSubscriptionsPerConnection <= 0 {
		c.MaxSubscriptionsPerConnection = DefaultMaxSubscriptionsPerConn
	}
	return c
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach a business module, so
// a malformed id is a client error rather than a database error. It does not
// validate version or variant nibbles: the goal is shape validation, and the
// module adds no dependency for this.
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
