package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// writeTimeout bounds a single frame write, so a stalled peer cannot hold a
// writer goroutine forever.
const writeTimeout = 10 * time.Second

// subscriber is the hub's view of a connection: something with a stable id that
// can accept a serialised frame without blocking the caller. It is an interface
// so the connection registry and subscription accounting can be tested with a
// fake, without a real socket.
type subscriber interface {
	// id returns the connection's unique id.
	id() string

	// enqueue accepts a serialised frame. It must never block: a client that
	// cannot keep up is dropped by the implementation, not waited for.
	enqueue(msg []byte)
}

// Hub owns the set of live connections and their subscriptions. It is the only
// place subscription state lives, and it is safe for concurrent use by many
// connections and the delivery loop at once.
//
// It holds no business state and performs no access checks: those are done by
// the gateway before a subscription is recorded, so the hub stays pure
// transport.
type Hub struct {
	mu    sync.RWMutex
	conns map[string]subscriber            // connection id -> connection
	subs  map[string]map[string]subscriber // channel -> connection id -> connection
	owned map[string]map[string]struct{}   // connection id -> channels it holds

	logger  *slog.Logger
	maxSubs int
}

// NewHub builds an empty hub.
func NewHub(cfg Config, logger *slog.Logger) *Hub {
	cfg = cfg.normalize()
	return &Hub{
		conns:   make(map[string]subscriber),
		subs:    make(map[string]map[string]subscriber),
		owned:   make(map[string]map[string]struct{}),
		logger:  logger,
		maxSubs: cfg.MaxSubscriptionsPerConnection,
	}
}

// register adds a connection to the hub.
func (h *Hub) register(c subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.conns[c.id()] = c
}

// unregister removes a connection and every subscription it holds. It is
// idempotent, so a connection that is torn down twice is harmless.
func (h *Hub) unregister(c subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()

	id := c.id()
	if _, ok := h.conns[id]; !ok {
		return
	}
	delete(h.conns, id)
	for channel := range h.owned[id] {
		if set, ok := h.subs[channel]; ok {
			delete(set, id)
			if len(set) == 0 {
				delete(h.subs, channel)
			}
		}
	}
	delete(h.owned, id)
}

// subscribe records that the connection with the given id wants the given
// channel. It refuses to exceed the per-connection subscription limit. It does
// not perform access checks; the caller must have done them.
func (h *Hub) subscribe(c subscriber, channel string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	id := c.id()
	if _, ok := h.owned[id][channel]; ok {
		// Already subscribed: idempotent.
		return nil
	}
	if len(h.owned[id]) >= h.maxSubs {
		return errTooManySubscriptions
	}

	if h.subs[channel] == nil {
		h.subs[channel] = make(map[string]subscriber)
	}
	h.subs[channel][id] = c
	if h.owned[id] == nil {
		h.owned[id] = make(map[string]struct{})
	}
	h.owned[id][channel] = struct{}{}
	return nil
}

// unsubscribe removes the connection's subscription to the given channel. It is
// idempotent.
func (h *Hub) unsubscribe(c subscriber, channel string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	id := c.id()
	delete(h.owned[id], channel)
	if set, ok := h.subs[channel]; ok {
		delete(set, id)
		if len(set) == 0 {
			delete(h.subs, channel)
		}
	}
}

// Broadcast delivers an event to every connection subscribed to its channel.
// The frame is serialised once and enqueued per connection without blocking, so
// one slow client can never stall another.
func (h *Hub) Broadcast(channel string, ev Event) {
	msg, err := json.Marshal(eventMessage{Type: serverEvent, Event: ev})
	if err != nil {
		h.logger.Error("marshal realtime event", "error", err, "type", ev.Type)
		return
	}

	h.mu.RLock()
	set := h.subs[channel]
	targets := make([]subscriber, 0, len(set))
	for _, c := range set {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		c.enqueue(msg)
	}
}

// SubscriberCount returns how many connections are subscribed to a channel. It
// is used by tests and diagnostics.
func (h *Hub) SubscriberCount(channel string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[channel])
}

// ConnectionCount returns how many connections are registered.
func (h *Hub) ConnectionCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}

// CloseAll closes every registered connection that can be closed. It is called
// on server shutdown so no WebSocket outlives the process that owns it.
func (h *Hub) CloseAll() {
	h.mu.RLock()
	targets := make([]subscriber, 0, len(h.conns))
	for _, c := range h.conns {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		if closer, ok := c.(interface{ close() }); ok {
			closer.close()
		}
	}
}

// conn is one live WebSocket connection: its protocol state, its outbound
// queue and the goroutines that service it.
type conn struct {
	connID    string
	accountID string
	ws        *websocket.Conn

	hub    *Hub
	access AccessChecker
	cfg    Config
	logger *slog.Logger

	// send is the outbound queue. It is bounded; a full queue means the client
	// is too slow and the connection is dropped. It is never closed, so a send
	// can never panic; the writer goroutine exits on ctx.
	send chan []byte

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once

	limiter *tokenBucket
}

// id implements subscriber.
func (c *conn) id() string { return c.connID }

// newConn builds a connection bound to a live WebSocket.
func newConn(id, accountID string, ws *websocket.Conn, hub *Hub, access AccessChecker, cfg Config, logger *slog.Logger) *conn {
	cfg = cfg.normalize()
	ctx, cancel := context.WithCancel(context.Background())
	return &conn{
		connID:    id,
		accountID: accountID,
		ws:        ws,
		hub:       hub,
		access:    access,
		cfg:       cfg,
		logger:    logger,
		send:      make(chan []byte, cfg.WriteQueueSize),
		ctx:       ctx,
		cancel:    cancel,
		limiter:   newTokenBucket(cfg.ControlRatePerSecond, cfg.ControlBurst),
	}
}

// enqueue queues an already-serialised frame. If the queue is full the client
// is too slow: the connection is closed rather than blocking the broadcaster.
func (c *conn) enqueue(msg []byte) {
	select {
	case c.send <- msg:
	default:
		c.logger.Warn("dropping slow realtime client", "connection_id", c.connID)
		c.close()
	}
}

// sendJSON marshals v and queues it.
func (c *conn) sendJSON(v any) {
	msg, err := json.Marshal(v)
	if err != nil {
		c.logger.Error("marshal realtime frame", "error", err, "connection_id", c.connID)
		return
	}
	c.enqueue(msg)
}

// close tears the connection down exactly once: it cancels the context, which
// stops the writer, ping and read loops, and closes the socket.
func (c *conn) close() {
	c.once.Do(func() {
		c.cancel()
		// Close performs the close handshake gracefully; the library bounds it.
		_ = c.ws.Close(websocket.StatusNormalClosure, "closing")
	})
}

// serve runs the connection until it ends: it starts the writer and ping
// goroutines, acknowledges the connection, and then reads control frames until
// the peer goes away. It blocks for the life of the connection.
func (c *conn) serve() {
	c.hub.register(c)
	go c.writeLoop()
	go c.pingLoop()

	c.sendJSON(connectedMessage{Type: serverConnected, ConnectionID: c.connID})
	c.readLoop()

	c.close()
	c.hub.unregister(c)
}

// readLoop reads inbound frames until the connection ends, handling subscribe
// and unsubscribe. All method calls on the WebSocket besides Read/Reader are
// safe concurrently, so the writer and ping goroutines run alongside it.
func (c *conn) readLoop() {
	c.ws.SetReadLimit(c.cfg.MaxInboundBytes)

	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			c.sendError(codeInvalidType, "only text frames are accepted", "")
			continue
		}

		// Rate-limit control frames so a connection cannot be used for a
		// trivial flood.
		if !c.limiter.allow(time.Now()) {
			c.sendError(codeRateLimited, "too many control frames", "")
			continue
		}

		c.handleControl(data)
	}
}

// handleControl decodes one inbound control frame and acts on it.
func (c *conn) handleControl(data []byte) {
	var msg clientMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		c.sendError(codeInvalidJSON, "frame is not valid JSON", "")
		return
	}

	switch msg.Type {
	case clientSubscribe:
		c.handleSubscribe(msg)
	case clientUnsubscribe:
		c.handleUnsubscribe(msg)
	default:
		c.sendError(codeInvalidType, "unknown message type", msg.RequestID)
	}
}

// handleSubscribe validates the channel, checks access through the owning
// module's public interface, and records the subscription.
func (c *conn) handleSubscribe(msg clientMessage) {
	channel, err := ParseChannel(msg.Channel)
	if err != nil {
		c.sendError(codeInvalidChannel, "invalid channel", msg.RequestID)
		return
	}

	if err := c.access.CanSubscribe(c.ctx, c.accountID, channel); err != nil {
		if errors.Is(err, ErrAccessDenied) {
			// A missing channel and a denied one are reported identically, so
			// existence is not disclosed.
			c.sendError(codeNotFound, "channel not found", msg.RequestID)
			return
		}
		c.logger.Error("realtime access check", "error", err, "connection_id", c.connID)
		c.sendError(codeInternalError, "internal error", msg.RequestID)
		return
	}

	if err := c.hub.subscribe(c, channel.String()); err != nil {
		if errors.Is(err, errTooManySubscriptions) {
			c.sendError(codeTooManySubscriptions, "too many subscriptions", msg.RequestID)
			return
		}
		c.sendError(codeInternalError, "internal error", msg.RequestID)
		return
	}

	c.sendJSON(ackMessage{Type: serverAck, Action: clientSubscribe, Channel: channel.String(), RequestID: msg.RequestID})
}

// handleUnsubscribe removes a subscription. Unsubscribing from a channel one is
// not subscribed to is a no-op that still acknowledges, which makes retries
// idempotent.
func (c *conn) handleUnsubscribe(msg clientMessage) {
	channel, err := ParseChannel(msg.Channel)
	if err != nil {
		c.sendError(codeInvalidChannel, "invalid channel", msg.RequestID)
		return
	}
	c.hub.unsubscribe(c, channel.String())
	c.sendJSON(ackMessage{Type: serverAck, Action: clientUnsubscribe, Channel: channel.String(), RequestID: msg.RequestID})
}

// sendError queues an error frame.
func (c *conn) sendError(code, message, requestID string) {
	c.sendJSON(errorMessage{Type: serverError, Error: errorBody{Code: code, Message: message, RequestID: requestID}})
}

// writeLoop serialises queued frames onto the socket. It exits when the context
// is cancelled; it never blocks the rest of the process.
func (c *conn) writeLoop() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case msg := <-c.send:
			ctx, cancel := context.WithTimeout(c.ctx, writeTimeout)
			err := c.ws.Write(ctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.close()
				return
			}
		}
	}
}

// pingLoop keeps the connection alive and detects a half-open one: it pings on
// an interval and treats a failed pong within the timeout as a dead peer.
func (c *conn) pingLoop() {
	ticker := time.NewTicker(c.cfg.PingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, pongTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.close()
				return
			}
		}
	}
}

// tokenBucket is a small rate limiter for control frames. Each connection has
// its own, accessed only from its read goroutine and the writer, guarded by a
// mutex so it is safe if that ever changes.
type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	rate   float64
	burst  float64
	last   time.Time
}

func newTokenBucket(rate float64, burst int) *tokenBucket {
	return &tokenBucket{tokens: float64(burst), rate: rate, burst: float64(burst)}
}

// allow consumes one token if available, refilling based on elapsed time.
func (b *tokenBucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.last.IsZero() {
		b.last = now
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
		b.last = now
	}

	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}
