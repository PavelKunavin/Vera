package playback

import (
	"testing"
	"time"
)

// base is a fixed instant used by the controlled-clock tests. No real sleeps are
// ever used: every instant is explicit.
var base = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// clockWithOffset builds a valid estimate whose server time is local + offset.
func clockWithOffset(offset, rtt time.Duration) ClockEstimate {
	return ClockEstimate{
		Offset:      offset,
		RTT:         rtt,
		LocalSample: base,
		Valid:       true,
	}
}

func TestDecideNoOpWithinTolerance(t *testing.T) {
	s := New(Thresholds{})
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 10000, UpdatedAt: base, Revision: 5},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base.Add(1 * time.Second),
		Local:    LocalState{Status: LocalPlaying, PositionMS: 10050, Speed: 1},
	}
	d := s.Decide(in)
	if d.Action != ActionNoOp {
		t.Fatalf("action = %s, want NO_OP (%s)", d.Action, d.Reason)
	}
	if d.ExpectedPositionMS != 11000 {
		t.Errorf("expected = %d, want 11000", d.ExpectedPositionMS)
	}
	if d.DriftMS != 950 {
		t.Errorf("drift = %d, want 950", d.DriftMS)
	}
}

func TestDecideServerPlayingLocalPaused(t *testing.T) {
	s := New(Thresholds{})
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 0, UpdatedAt: base},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base,
		Local:    LocalState{Status: LocalPaused, PositionMS: 0},
	}
	if d := s.Decide(in); d.Action != ActionPlay {
		t.Fatalf("action = %s, want PLAY", d.Action)
	}
}

func TestDecideServerPausedLocalPlaying(t *testing.T) {
	s := New(Thresholds{})
	in := Input{
		Server:   ServerState{Status: ServerPaused, PositionMS: 5000, UpdatedAt: base},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base.Add(10 * time.Second),
		Local:    LocalState{Status: LocalPlaying, PositionMS: 15000},
	}
	if d := s.Decide(in); d.Action != ActionPause {
		t.Fatalf("action = %s, want PAUSE", d.Action)
	}
}

func TestDecideSmallDriftNoOp(t *testing.T) {
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 2 * time.Second})
	in := Input{
		Server:   ServerState{Status: ServerPaused, PositionMS: 1000, UpdatedAt: base},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base,
		Local:    LocalState{Status: LocalPaused, PositionMS: 1150},
	}
	if d := s.Decide(in); d.Action != ActionNoOp {
		t.Fatalf("action = %s, want NO_OP (%s)", d.Action, d.Reason)
	}
}

func TestDecideMediumDriftSpeedAdjust(t *testing.T) {
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 2 * time.Second, SpeedCorrectionFactor: 0.05})
	in := Input{
		Server:        ServerState{Status: ServerPaused, PositionMS: 1000, UpdatedAt: base},
		Clock:         clockWithOffset(0, 20*time.Millisecond),
		LocalNow:      base,
		Local:         LocalState{Status: LocalPaused, PositionMS: 1500},
		SupportsSpeed: true,
	}
	d := s.Decide(in)
	if d.Action != ActionAdjustSpeed {
		t.Fatalf("action = %s, want ADJUST_SPEED (%s)", d.Action, d.Reason)
	}
	if d.TargetSpeed != 0.95 {
		t.Errorf("target speed = %v, want 0.95 (local is ahead)", d.TargetSpeed)
	}
}

func TestDecideMediumDriftBehindSpeedsUp(t *testing.T) {
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 2 * time.Second, SpeedCorrectionFactor: 0.05})
	in := Input{
		Server:        ServerState{Status: ServerPaused, PositionMS: 1000, UpdatedAt: base},
		Clock:         clockWithOffset(0, 20*time.Millisecond),
		LocalNow:      base,
		Local:         LocalState{Status: LocalPaused, PositionMS: 500},
		SupportsSpeed: true,
	}
	d := s.Decide(in)
	if d.Action != ActionAdjustSpeed || d.TargetSpeed != 1.05 {
		t.Fatalf("action/speed = %s/%v, want ADJUST_SPEED/1.05", d.Action, d.TargetSpeed)
	}
}

func TestDecideMediumDriftWithoutSpeedCapabilityNoOps(t *testing.T) {
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 2 * time.Second})
	in := Input{
		Server:        ServerState{Status: ServerPaused, PositionMS: 1000, UpdatedAt: base},
		Clock:         clockWithOffset(0, 20*time.Millisecond),
		LocalNow:      base,
		Local:         LocalState{Status: LocalPaused, PositionMS: 1500},
		SupportsSpeed: false,
	}
	if d := s.Decide(in); d.Action != ActionNoOp {
		t.Fatalf("action = %s, want NO_OP without speed capability", d.Action)
	}
}

func TestDecideMediumDriftNoisyClockNoOps(t *testing.T) {
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 2 * time.Second, MaxTrustedRTT: 500 * time.Millisecond})
	in := Input{
		Server:        ServerState{Status: ServerPaused, PositionMS: 1000, UpdatedAt: base},
		Clock:         clockWithOffset(0, 3*time.Second),
		LocalNow:      base,
		Local:         LocalState{Status: LocalPaused, PositionMS: 1500},
		SupportsSpeed: true,
	}
	if d := s.Decide(in); d.Action != ActionNoOp {
		t.Fatalf("action = %s, want NO_OP with a noisy clock", d.Action)
	}
}

func TestDecideLargeDriftSeeks(t *testing.T) {
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 1 * time.Second})
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 10000, UpdatedAt: base, Revision: 4},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base.Add(2 * time.Second),
		Local:    LocalState{Status: LocalPlaying, PositionMS: 200000, Speed: 1},
	}
	d := s.Decide(in)
	if d.Action != ActionSeek {
		t.Fatalf("action = %s, want SEEK (%s)", d.Action, d.Reason)
	}
	if d.SeekPositionMS != 12000 {
		t.Errorf("seek position = %d, want 12000", d.SeekPositionMS)
	}
}

func TestDecidePlayingUsesServerClockForExpected(t *testing.T) {
	// Offset 5s ahead of local; the server anchor is 1s in the past relative to
	// the estimated server time, so expected = 1000 + 1000 = 2000.
	s := New(Thresholds{})
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 1000, UpdatedAt: base.Add(5 * time.Second).Add(-1 * time.Second)},
		Clock:    clockWithOffset(5*time.Second, 20*time.Millisecond),
		LocalNow: base,
		Local:    LocalState{Status: LocalPlaying, PositionMS: 2000, Speed: 1},
	}
	d := s.Decide(in)
	if d.ExpectedPositionMS != 2000 {
		t.Errorf("expected = %d, want 2000", d.ExpectedPositionMS)
	}
	if d.Action != ActionNoOp {
		t.Errorf("action = %s, want NO_OP", d.Action)
	}
}

func TestDecideBufferingNoAction(t *testing.T) {
	s := New(Thresholds{})
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 0, UpdatedAt: base},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base.Add(30 * time.Second),
		Local:    LocalState{Status: LocalBuffering, PositionMS: 0},
	}
	if d := s.Decide(in); d.Action != ActionNoOp {
		t.Fatalf("action = %s, want NO_OP while buffering", d.Action)
	}
}

func TestDecideNegativePositionClamped(t *testing.T) {
	s := New(Thresholds{})
	// A server anchor in the future (clock skew) must not yield a negative
	// expected position.
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 100, UpdatedAt: base.Add(time.Hour)},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base,
		Local:    LocalState{Status: LocalPlaying, PositionMS: 100, Speed: 1},
	}
	d := s.Decide(in)
	if d.ExpectedPositionMS < 0 {
		t.Fatalf("expected = %d, want non-negative", d.ExpectedPositionMS)
	}
}

func TestDecideReturnToNormalSpeed(t *testing.T) {
	// The player is running at an adjusted speed but is now within tolerance;
	// it must be returned to normal speed.
	s := New(Thresholds{SmallDrift: 200 * time.Millisecond, MediumDrift: 2 * time.Second})
	in := Input{
		Server:   ServerState{Status: ServerPlaying, PositionMS: 1000, UpdatedAt: base},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base,
		Local:    LocalState{Status: LocalPlaying, PositionMS: 1050, Speed: 1.05},
	}
	d := s.Decide(in)
	if d.Action != ActionAdjustSpeed || d.TargetSpeed != 1 {
		t.Fatalf("action/speed = %s/%v, want ADJUST_SPEED/1", d.Action, d.TargetSpeed)
	}
}

func TestDecideSpeedClamped(t *testing.T) {
	s := New(Thresholds{
		SmallDrift:            100 * time.Millisecond,
		MediumDrift:           5 * time.Second,
		SpeedCorrectionFactor: 0.5,
		MaxSpeed:              1.1,
		MinSpeed:              0.9,
	})
	in := Input{
		Server:        ServerState{Status: ServerPaused, PositionMS: 1000, UpdatedAt: base},
		Clock:         clockWithOffset(0, 20*time.Millisecond),
		LocalNow:      base,
		Local:         LocalState{Status: LocalPaused, PositionMS: 500},
		SupportsSpeed: true,
	}
	d := s.Decide(in)
	if d.TargetSpeed != 1.1 {
		t.Errorf("target speed = %v, want clamped to 1.1", d.TargetSpeed)
	}
}

func TestDecideUnknownServerStatusNoOp(t *testing.T) {
	s := New(Thresholds{})
	in := Input{
		Server:   ServerState{Status: "weird", PositionMS: 0, UpdatedAt: base},
		Clock:    clockWithOffset(0, 20*time.Millisecond),
		LocalNow: base,
		Local:    LocalState{Status: LocalPaused, PositionMS: 0},
	}
	if d := s.Decide(in); d.Action != ActionNoOp {
		t.Fatalf("action = %s, want NO_OP for an unknown server status", d.Action)
	}
}

func TestThresholdsDefaultsApplied(t *testing.T) {
	s := New(Thresholds{})
	th := s.Thresholds()
	if th.SmallDrift != DefaultSmallDrift {
		t.Errorf("small drift = %v, want %v", th.SmallDrift, DefaultSmallDrift)
	}
	if th.MediumDrift != DefaultMediumDrift {
		t.Errorf("medium drift = %v, want %v", th.MediumDrift, DefaultMediumDrift)
	}
	if th.MaxSpeed != DefaultMaxSpeed || th.MinSpeed != DefaultMinSpeed {
		t.Errorf("speed bounds = %v/%v, want %v/%v", th.MinSpeed, th.MaxSpeed, DefaultMinSpeed, DefaultMaxSpeed)
	}
}

func TestClockEstimatorKeepsTightestRTT(t *testing.T) {
	e := NewClockEstimator()
	sentFirst := base
	receivedFirst := base.Add(400 * time.Millisecond)
	first := e.Sample(sentFirst, receivedFirst, base.Add(200*time.Millisecond))

	// A later, tighter exchange.
	sentSecond := base.Add(time.Minute)
	receivedSecond := base.Add(time.Minute + 20*time.Millisecond)
	second := e.Sample(sentSecond, receivedSecond, base.Add(time.Minute+10*time.Millisecond))

	if second.RTT != 20*time.Millisecond {
		t.Errorf("kept RTT = %v, want 20ms", second.RTT)
	}
	best, ok := e.Estimate()
	if !ok || best.RTT != second.RTT {
		t.Errorf("best = %+v ok=%v, want the tighter sample", best, ok)
	}
	if first.Offset != second.Offset {
		t.Errorf("offsets differ: %v vs %v (both should estimate ~0)", first.Offset, second.Offset)
	}
}

func TestClockEstimatorIgnoresNoisierSample(t *testing.T) {
	e := NewClockEstimator()
	e.Sample(base, base.Add(20*time.Millisecond), base.Add(10*time.Millisecond))
	e.Sample(base.Add(time.Minute), base.Add(time.Minute+2*time.Second), base.Add(time.Minute+time.Second))

	best, _ := e.Estimate()
	if best.RTT != 20*time.Millisecond {
		t.Errorf("kept RTT = %v, want the tighter 20ms sample", best.RTT)
	}
}

func TestClockEstimateServerTime(t *testing.T) {
	c := clockWithOffset(5*time.Second, 20*time.Millisecond)
	got, ok := c.ServerTime(base.Add(10 * time.Second))
	if !ok {
		t.Fatal("ServerTime reported not valid")
	}
	want := base.Add(10 * time.Second).Add(5 * time.Second)
	if !got.Equal(want) {
		t.Errorf("server time = %v, want %v", got, want)
	}
}

func TestClockEstimateInvalid(t *testing.T) {
	var c ClockEstimate
	got, ok := c.ServerTime(base)
	if ok {
		t.Error("invalid estimate reported valid")
	}
	if !got.Equal(base) {
		t.Errorf("invalid estimate server time = %v, want local instant", got)
	}
}

func TestClockEstimatorReset(t *testing.T) {
	e := NewClockEstimator()
	e.Sample(base, base.Add(20*time.Millisecond), base.Add(10*time.Millisecond))
	e.Reset()
	if _, ok := e.Estimate(); ok {
		t.Error("estimate still present after Reset")
	}
}
