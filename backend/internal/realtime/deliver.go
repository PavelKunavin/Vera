package realtime

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
)

// OutboxReader is the read side of the platform outbox the delivery loop needs.
// It is defined here (at the consumer) so the loop can be tested with a fake.
type OutboxReader interface {
	ReadAfter(ctx context.Context, afterSeq int64, limit int) ([]outbox.Event, error)
	LastSeq(ctx context.Context) (int64, error)
}

// OutboxListener is the wake-up side of the outbox. Wait blocks until a new
// event has been committed or ctx ends. It is optional: when nil, the delivery
// loop still reconciles on its timer, so a missed signal can never stall
// delivery.
type OutboxListener interface {
	Wait(ctx context.Context) error
}

// readBatch bounds one read from the outbox, so a large backlog is drained in
// chunks rather than loaded entirely into memory.
const readBatch = 100

// Deliverer reads committed outbox events and broadcasts them to subscribed
// connections. It is the bridge between the transport and the rest of the
// system, and it holds no business logic: it routes an opaque event to the
// connections subscribed to the event's topic.
//
// Delivery is best-effort. The outbox is the source of truth and survives a
// restart; the deliverer remembers the last delivered seq and resumes from
// there, so a crash does not lose a committed event. A client that is
// disconnected simply misses the live delivery; it recovers current state
// through the owning module's REST API, and it can discard an event it has
// already seen by its stable id.
type Deliverer struct {
	store    OutboxReader
	listener OutboxListener
	hub      *Hub
	logger   *slog.Logger
	interval time.Duration

	lastSeq int64
}

// NewDeliverer builds a deliverer. A nil listener means notification-driven
// wake-up is unavailable and only the reconcile timer drives delivery.
func NewDeliverer(store OutboxReader, listener OutboxListener, hub *Hub, cfg Config, logger *slog.Logger) *Deliverer {
	cfg = cfg.normalize()
	return &Deliverer{
		store:    store,
		listener: listener,
		hub:      hub,
		logger:   logger,
		interval: cfg.ReconcileInterval,
	}
}

// Run drives delivery until ctx ends. It first records the current outbox
// position so only events committed from now on are delivered (replaying
// history is deliberately out of scope; clients recover current state through
// the owning module's REST API), then waits for a notification or the reconcile
// interval and drains. It never treats a notification as a queue: every wake-up
// is followed by a read of the outbox, so a lost notification cannot lose an
// event.
func (d *Deliverer) Run(ctx context.Context) {
	if seq, err := d.store.LastSeq(ctx); err != nil {
		d.logger.Error("realtime read outbox position", "error", err)
	} else {
		d.lastSeq = seq
	}

	for {
		if err := d.drain(ctx); err != nil && !errors.Is(err, context.Canceled) {
			d.logger.Error("realtime outbox drain", "error", err)
		}

		timer := time.NewTimer(d.interval)
		if d.listener != nil {
			// The listener blocks in its own goroutine; a notification or the
			// timer, whichever first, triggers the next drain.
			notified := make(chan struct{}, 1)
			go d.wait(ctx, notified)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-notified:
				timer.Stop()
			}
		} else {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

// wait blocks on the listener and signals notified when it wakes. It returns
// when ctx ends.
func (d *Deliverer) wait(ctx context.Context, notified chan<- struct{}) {
	if err := d.listener.Wait(ctx); err != nil {
		return
	}
	select {
	case notified <- struct{}{}:
	default:
	}
}

// drain reads and broadcasts everything committed after lastSeq, in batches.
func (d *Deliverer) drain(ctx context.Context) error {
	for {
		events, err := d.store.ReadAfter(ctx, d.lastSeq, readBatch)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}

		for _, ev := range events {
			d.hub.Broadcast(ev.Topic, wireEvent(ev))
			d.lastSeq = ev.Seq
		}

		if len(events) < readBatch {
			return nil
		}
	}
}

// wireEvent maps a stored outbox event to the frame delivered to clients. The
// event id is preserved so a client can de-duplicate a redelivery.
func wireEvent(ev outbox.Event) Event {
	return Event{
		ID:        ev.EventID,
		Type:      ev.Type,
		Channel:   ev.Topic,
		CreatedAt: ev.CreatedAt,
		Payload:   ev.Payload,
	}
}
