// Package playback implements the Vera playback synchronization core: a pure,
// framework-independent calculation of what a media player should do to stay in
// step with the server-authoritative playback state of a viewing session.
//
// It is deliberately independent of Android, Media3/ExoPlayer and of any
// concrete media player: it takes an estimated server time, the server's
// playback snapshot and the local player's own position and status, and returns
// a single decision. The same logic can be ported to the iOS client and driven
// by test vectors, because it has no platform dependency and no I/O of its own.
//
// The package is the reference implementation and the written contract for the
// future Kotlin client: the server is the source of truth, the client computes a
// target position from server time (never from the device clock as absolute
// truth), and applies one of a small, closed set of corrections. It performs no
// network I/O and no playback itself; estimating the server time offset is a
// separate, testable concern in this package (see clock.go).
//
// This package lives in the backend repository as the canonical, tested
// specification of the algorithm. It is not wired into the server runtime.
package playback

import "time"

// Action is the correction the synchronizer asks the media player to apply.
// The set is closed and small on purpose: a player implements exactly these.
type Action string

const (
	// ActionNoOp means the player is close enough; it should do nothing. It
	// also covers a state where no safe correction is available (for example a
	// buffering local player), so "no op" is always an acceptable outcome.
	ActionNoOp Action = "NO_OP"

	// ActionPlay means the local player should be playing but is paused.
	ActionPlay Action = "PLAY"

	// ActionPause means the local player should be paused but is playing.
	ActionPause Action = "PAUSE"

	// ActionSeek means the local player should jump to Decision.SeekPositionMS.
	ActionSeek Action = "SEEK"

	// ActionAdjustSpeed means the local player should change its playback speed
	// to Decision.TargetSpeed for a soft correction. It is only ever returned
	// when the caller declares that the player supports speed adjustment.
	ActionAdjustSpeed Action = "ADJUST_SPEED"
)

// ServerStatus is the playback status the server holds for a session.
type ServerStatus string

const (
	// ServerPlaying means the session is playing on the server.
	ServerPlaying ServerStatus = "playing"

	// ServerPaused means the session is paused on the server.
	ServerPaused ServerStatus = "paused"
)

// LocalStatus is the media player's own status.
type LocalStatus string

const (
	// LocalPlaying means the player is playing at normal or adjusted speed.
	LocalPlaying LocalStatus = "playing"

	// LocalPaused means the player is paused.
	LocalPaused LocalStatus = "paused"

	// LocalBuffering means the player cannot currently advance (it is filling
	// its buffer). The synchronizer never forces a correction on a buffering
	// player: it cannot act on it, and forcing one would only churn the state.
	LocalBuffering LocalStatus = "buffering"

	// LocalEnded means the player has reached the end of the content.
	LocalEnded LocalStatus = "ended"
)

// ServerState is the server-authoritative playback state as seen by a client.
// It mirrors the viewing module's PlaybackState without depending on it, so the
// core stays portable.
type ServerState struct {
	// Status is the server's playback status.
	Status ServerStatus

	// PositionMS is the anchor position: the position at UpdatedAt when
	// playing, the frozen position when paused.
	PositionMS int64

	// UpdatedAt is the server-time anchor (the ViewingSession playback state's
	// updated_at). It is a server timestamp, not a device one.
	UpdatedAt time.Time

	// Revision is the server state version. The client records which revision
	// it has applied so a newer snapshot supersedes an older one.
	Revision int64
}

// LocalState is the media player's own state, as reported by the player.
type LocalState struct {
	// Status is the player's status.
	Status LocalStatus

	// PositionMS is the player's current position in milliseconds.
	PositionMS int64

	// Speed is the player's current playback speed; 1.0 is normal. It is used
	// to return a speed-adjusted player to normal once it has caught up.
	Speed float64
}

// Input is the complete input to one synchronization decision.
type Input struct {
	// Server is the latest server-authoritative snapshot.
	Server ServerState

	// Clock is the estimated relation between the local clock and the server
	// clock (see clock.go). The synchronizer uses it to know the server time
	// without trusting the device clock as absolute truth.
	Clock ClockEstimate

	// LocalNow is the current local time, read from a monotonic source. It is
	// supplied by the caller so the decision is a pure function of its inputs
	// and is fully testable with controlled clocks.
	LocalNow time.Time

	// Local is the media player's own state.
	Local LocalState

	// AppliedRevision is the server revision the client has already applied.
	// When Server.Revision is greater, the snapshot is new and simply
	// supersedes the old one; the synchronizer always acts on the snapshot it
	// is given, so a client that re-evaluates with a newer snapshot converges.
	AppliedRevision int64

	// SupportsSpeed declares whether the media player can adjust playback
	// speed. When false, the medium correction zone degrades to no op (the
	// large zone still seeks), so the synchronizer never asks for a capability
	// the player lacks.
	SupportsSpeed bool
}

// Decision is the synchronizer's answer for one decision.
type Decision struct {
	// Action is the correction to apply.
	Action Action

	// SeekPositionMS is the position to seek to, valid when Action is
	// ActionSeek. It is always non-negative.
	SeekPositionMS int64

	// TargetSpeed is the speed to apply, valid when Action is ActionAdjustSpeed.
	// It is above 1.0 to catch up and below 1.0 to fall back; 1.0 restores
	// normal speed once the player is close enough.
	TargetSpeed float64

	// ExpectedPositionMS is the position the server state implies at the
	// estimated server time. It is reported for diagnostics and tests; it is
	// non-negative. It is set for every action, including ActionNoOp.
	ExpectedPositionMS int64

	// DriftMS is ExpectedPositionMS - Local.PositionMS: positive when the local
	// player is behind the server, negative when it is ahead. It is reported
	// for diagnostics and tests.
	DriftMS int64

	// Reason is a short, stable, human-readable explanation of the decision.
	Reason string
}

// Thresholds centralizes every numeric tolerance the algorithm uses, so no magic
// numbers are scattered through the code and every value is testable. Zero
// fields fall back to the documented defaults in normalize.
type Thresholds struct {
	// SmallDrift is the tolerance within which no correction is applied. A
	// drift at or below this is invisible to a viewer.
	SmallDrift time.Duration

	// MediumDrift is the upper bound of the soft-correction zone. A drift above
	// SmallDrift and at or below MediumDrift is corrected with a speed change
	// (when supported); a drift above MediumDrift is corrected with a seek.
	MediumDrift time.Duration

	// SpeedCorrectionFactor is the relative speed change used for a soft
	// correction, for example 0.05 for 1.05x/0.95x.
	SpeedCorrectionFactor float64

	// MaxSpeed and MinSpeed clamp TargetSpeed. They bound how aggressively the
	// synchronizer may change speed.
	MaxSpeed float64
	MinSpeed float64

	// MaxTrustedRTT is the largest round-trip time for which the clock estimate
	// is trusted for a soft correction. A noisier estimate makes a speed change
	// counterproductive, so above this the medium zone degrades to no op.
	MaxTrustedRTT time.Duration
}

// Documented default thresholds. They are deliberately conservative starting
// points, not measured requirements: the architecture decision records that the
// tolerable drift, correction zones and speed bounds still need measurement on
// real devices and streams. They live here, in one place, so tuning them does
// not touch the algorithm.
const (
	DefaultSmallDrift            = 150 * time.Millisecond
	DefaultMediumDrift           = 1000 * time.Millisecond
	DefaultSpeedCorrectionFactor = 0.05
	DefaultMaxSpeed              = 1.1
	DefaultMinSpeed              = 0.9
	DefaultMaxTrustedRTT         = 2 * time.Second
)

// normalize fills zero fields with their defaults and clamps inconsistent ones.
func (t Thresholds) normalize() Thresholds {
	if t.SmallDrift <= 0 {
		t.SmallDrift = DefaultSmallDrift
	}
	if t.MediumDrift <= 0 {
		t.MediumDrift = DefaultMediumDrift
	}
	if t.MediumDrift < t.SmallDrift {
		t.MediumDrift = t.SmallDrift
	}
	if t.SpeedCorrectionFactor <= 0 {
		t.SpeedCorrectionFactor = DefaultSpeedCorrectionFactor
	}
	if t.MaxSpeed <= 1 {
		t.MaxSpeed = DefaultMaxSpeed
	}
	if t.MinSpeed <= 0 || t.MinSpeed >= 1 {
		t.MinSpeed = DefaultMinSpeed
	}
	if t.MaxTrustedRTT <= 0 {
		t.MaxTrustedRTT = DefaultMaxTrustedRTT
	}
	return t
}

// Synchronizer is the pure synchronization core. It holds only the centralized
// thresholds and is stateless otherwise, so one instance may be reused for every
// decision and every session.
type Synchronizer struct {
	thresholds Thresholds
}

// New returns a synchronizer with the given thresholds. Zero fields fall back to
// the documented defaults.
func New(thresholds Thresholds) *Synchronizer {
	return &Synchronizer{thresholds: thresholds.normalize()}
}

// Thresholds returns the normalized thresholds in use, so callers and tests can
// observe them.
func (s *Synchronizer) Thresholds() Thresholds {
	return s.thresholds
}
