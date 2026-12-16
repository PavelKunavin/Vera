package playback

import "time"

// ClockEstimate is the estimated relation between the local monotonic clock and
// the server clock, derived from a request/response exchange. It deliberately
// does not treat the device wall clock as absolute truth: only the offset
// between the two clocks is estimated, and only from measured round trips.
//
// The estimate answers one question: given a local monotonic instant, what is
// the server time? See ServerTime.
type ClockEstimate struct {
	// Offset is the estimated server time minus the local time at the instant
	// the local time was sampled. A positive offset means the server clock is
	// ahead of the local one.
	Offset time.Duration

	// RTT is the round-trip time of the exchange the estimate came from. It is
	// the uncertainty of the estimate: the true offset is within roughly
	// +/- RTT/2 of Offset. The synchronizer uses it to decide whether an
	// estimate is trustworthy enough for a soft correction.
	RTT time.Duration

	// LocalSample is the local monotonic instant the offset is relative to (the
	// midpoint of the exchange it was measured from).
	LocalSample time.Time

	// Valid reports whether an estimate has been made. A zero ClockEstimate is
	// not valid, so the synchronizer can tell "unknown" from "offset zero".
	Valid bool
}

// ServerTime estimates the server time at the given local instant. When no
// estimate has been made it returns the local instant unchanged and false, so
// the caller knows the server time is not really known.
//
// The offset is the constant difference between the two clocks (they tick at
// the same rate), so the server time is simply the local instant advanced by the
// offset; no elapsed term is added, or it would be counted twice.
func (c ClockEstimate) ServerTime(localNow time.Time) (time.Time, bool) {
	if !c.Valid {
		return localNow, false
	}
	return localNow.Add(c.Offset), true
}

// ClockEstimator estimates the local/server clock offset from request/response
// exchanges. It is intentionally simple and practical: the standard, NTP-style
// assumption is that the request and the response each take half of the measured
// round trip, so the server time at the midpoint of the exchange is
// serverAt + RTT/2. This is not a full NTP implementation and makes no attempt
// to filter asymmetric paths; it is enough to keep a group's playback aligned
// within the algorithm's tolerances.
//
// A ClockEstimator is not safe for concurrent use; one belongs to one connection
// or one measurement loop.
type ClockEstimator struct {
	best     ClockEstimate
	haveBest bool
}

// NewClockEstimator returns an estimator with no sample yet.
func NewClockEstimator() *ClockEstimator {
	return &ClockEstimator{}
}

// Sample records one completed exchange and returns the resulting estimate. The
// caller supplies the local monotonic instants at which the request was sent and
// the response was received, and the server time the response carried (for
// example, the snapshot's serverTime). The sample with the smallest round trip
// is kept, because a low-RTT exchange bounds the offset far more tightly than a
// noisy one.
func (e *ClockEstimator) Sample(sentAt, receivedAt time.Time, serverTime time.Time) ClockEstimate {
	rtt := receivedAt.Sub(sentAt)
	if rtt < 0 {
		rtt = 0
	}

	// Assume the response was produced at the midpoint of the exchange.
	midpoint := sentAt.Add(rtt / 2)
	estimate := ClockEstimate{
		Offset:      serverTime.Sub(midpoint),
		RTT:         rtt,
		LocalSample: receivedAt,
		Valid:       true,
	}

	// Keep the tightest bound we have seen. A first sample is always kept; a
	// later one replaces it only when it is at least as tight.
	if !e.haveBest || estimate.RTT <= e.best.RTT {
		e.best = estimate
		e.haveBest = true
	}
	return e.best
}

// Estimate returns the best estimate so far. The second result is false when no
// sample has been taken.
func (e *ClockEstimator) Estimate() (ClockEstimate, bool) {
	if !e.haveBest {
		return ClockEstimate{}, false
	}
	return e.best, true
}

// Reset discards the current estimate, for example after a long disconnect when
// the offset may have shifted.
func (e *ClockEstimator) Reset() {
	e.best = ClockEstimate{}
	e.haveBest = false
}
