package playback

import (
	"fmt"
	"time"
)

// Decide computes the correction a media player should apply to stay in step
// with the server. It is a pure function of its input: no clocks are read, no
// I/O is performed, and no state outside the synchronizer's thresholds is used.
//
// The algorithm:
//
//  1. Compute the position the server state implies at the estimated server
//     time: expected = position_ms + (server_now - updated_at) when playing,
//     position_ms when paused, never negative. "server_now" is the localNow
//     instant translated through the clock estimate, so the device clock is not
//     used as absolute truth.
//
//  2. Reconcile the *transport* (play/pause) first, because it is coarse and a
//     speed or seek correction is meaningless while the transport disagrees. A
//     buffering or ended local player is left alone: it cannot act, and forcing
//     a correction would only churn.
//
//  3. With the transport in agreement, compare the local position with expected
//     and correct within one of three drift zones:
//     - small  (|drift| <= SmallDrift): no op;
//     - medium (|drift| <= MediumDrift): a soft speed change, when the player
//     supports it and the clock estimate is trustworthy, otherwise no op;
//     - large  (|drift| >  MediumDrift): a seek to expected.
func (s *Synchronizer) Decide(in Input) Decision {
	expected := s.expectedPosition(in)

	// A local player that cannot advance (buffering) or has stopped (ended) is
	// never forced. The server state is still authoritative, but there is no
	// safe action on a stalled player, so the correct decision is to wait.
	if in.Local.Status == LocalBuffering || in.Local.Status == LocalEnded {
		return Decision{
			Action:             ActionNoOp,
			ExpectedPositionMS: expected,
			DriftMS:            expected - in.Local.PositionMS,
			Reason:             "local player cannot act (stalled or ended)",
		}
	}

	// Transport reconciliation: the play/pause state must agree before position
	// correction is meaningful.
	switch in.Server.Status {
	case ServerPlaying:
		if in.Local.Status != LocalPlaying {
			return Decision{
				Action:             ActionPlay,
				ExpectedPositionMS: expected,
				DriftMS:            expected - in.Local.PositionMS,
				Reason:             "server is playing but the local player is not",
			}
		}
	case ServerPaused:
		if in.Local.Status == LocalPlaying {
			return Decision{
				Action:             ActionPause,
				ExpectedPositionMS: expected,
				DriftMS:            expected - in.Local.PositionMS,
				Reason:             "server is paused but the local player is playing",
			}
		}
	default:
		// An unknown server status is not a safe thing to act on.
		return Decision{
			Action:             ActionNoOp,
			ExpectedPositionMS: expected,
			DriftMS:            expected - in.Local.PositionMS,
			Reason:             "unknown server status",
		}
	}

	drift := expected - in.Local.PositionMS
	absDrift := drift
	if absDrift < 0 {
		absDrift = -absDrift
	}
	driftDuration := durationMS(absDrift)

	// A player that is already running faster or slower than normal (from an
	// earlier soft correction) is returned to normal speed once it has caught
	// up, so the correction is self-limiting.
	if in.Local.Status == LocalPlaying && in.Local.Speed != 1 && in.Local.Speed != 0 {
		if driftDuration <= s.thresholds.SmallDrift {
			return Decision{
				Action:             ActionAdjustSpeed,
				TargetSpeed:        1,
				ExpectedPositionMS: expected,
				DriftMS:            drift,
				Reason:             "return to normal speed after catching up",
			}
		}
	}

	switch {
	case driftDuration <= s.thresholds.SmallDrift:
		return Decision{
			Action:             ActionNoOp,
			ExpectedPositionMS: expected,
			DriftMS:            drift,
			Reason:             "within the small-drift tolerance",
		}

	case driftDuration <= s.thresholds.MediumDrift:
		// Medium zone: a soft correction, but only when it is both supported
		// and likely to help. A noisy clock estimate makes a small speed change
		// unhelpful, so it degrades to no op.
		if !in.SupportsSpeed || !in.Clock.Valid || in.Clock.RTT > s.thresholds.MaxTrustedRTT {
			return Decision{
				Action:             ActionNoOp,
				ExpectedPositionMS: expected,
				DriftMS:            drift,
				Reason:             "medium drift but no safe soft correction available",
			}
		}
		// Behind the server: play faster. Ahead: play slower.
		target := 1 + s.thresholds.SpeedCorrectionFactor
		if drift < 0 {
			target = 1 - s.thresholds.SpeedCorrectionFactor
		}
		target = clampSpeed(target, s.thresholds.MinSpeed, s.thresholds.MaxSpeed)
		return Decision{
			Action:             ActionAdjustSpeed,
			TargetSpeed:        target,
			ExpectedPositionMS: expected,
			DriftMS:            drift,
			Reason:             "medium drift corrected with a speed adjustment",
		}

	default:
		return Decision{
			Action:             ActionSeek,
			SeekPositionMS:     expected,
			ExpectedPositionMS: expected,
			DriftMS:            drift,
			Reason:             "large drift corrected with a seek",
		}
	}
}

// expectedPosition computes the server-implied position at the estimated server
// time, never negative. It is the one place the position formula lives.
func (s *Synchronizer) expectedPosition(in Input) int64 {
	position := in.Server.PositionMS
	if in.Server.Status == ServerPlaying {
		serverNow, _ := in.Clock.ServerTime(in.LocalNow)
		elapsed := serverNow.Sub(in.Server.UpdatedAt)
		if elapsed > 0 {
			position += elapsed.Milliseconds()
		}
	}
	if position < 0 {
		return 0
	}
	return position
}

// durationMS converts a non-negative millisecond count to a Duration.
func durationMS(ms int64) time.Duration {
	return time.Duration(ms) * time.Millisecond
}

// clampSpeed bounds a speed to [min, max].
func clampSpeed(speed, min, max float64) float64 {
	if speed < min {
		return min
	}
	if speed > max {
		return max
	}
	return speed
}

// Explain renders a decision as a short human-readable string. It exists for
// logging and tests; it is never part of the wire contract.
func (d Decision) Explain() string {
	switch d.Action {
	case ActionSeek:
		return fmt.Sprintf("SEEK to %dms (%s)", d.SeekPositionMS, d.Reason)
	case ActionAdjustSpeed:
		return fmt.Sprintf("ADJUST_SPEED to %.3fx (%s)", d.TargetSpeed, d.Reason)
	default:
		return fmt.Sprintf("%s (%s)", d.Action, d.Reason)
	}
}
