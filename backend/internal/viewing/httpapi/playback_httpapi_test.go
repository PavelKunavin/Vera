package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

func samplePlayback() viewing.PlaybackState {
	return viewing.PlaybackState{
		SessionID:    "11111111-1111-1111-1111-111111111111",
		Status:       viewing.PlaybackPlaying,
		PositionMS:   42000,
		UpdatedAt:    time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		Revision:     3,
		ControllerID: "acc-1",
		CreatedAt:    time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestGetPlaybackSnapshot(t *testing.T) {
	fake := noopViewing(t)
	fake.snapFn = func(_ context.Context, accountID, sessionID string) (viewing.PlaybackSnapshot, error) {
		if accountID != "acc-1" {
			t.Errorf("accountID = %q, want acc-1", accountID)
		}
		return viewing.PlaybackSnapshot{
			State:              samplePlayback(),
			ServerTime:         time.Date(2026, 6, 1, 0, 0, 5, 0, time.UTC),
			ExpectedPositionMS: 47000,
		}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback", "", "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp playbackSnapshotResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "playing" || resp.Revision != 3 || resp.ExpectedPositionMS != 47000 {
		t.Errorf("resp = %+v, want playing rev 3 expected 47000", resp)
	}
}

func TestGetPlaybackUnavailable(t *testing.T) {
	fake := noopViewing(t)
	fake.snapFn = func(context.Context, string, string) (viewing.PlaybackSnapshot, error) {
		return viewing.PlaybackSnapshot{}, viewing.ErrPlaybackUnavailable
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodGet,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback", "", "token-abc")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "playback_unavailable" {
		t.Errorf("code = %q, want playback_unavailable", code)
	}
}

func TestPlayPassesRevisionAndReturnsState(t *testing.T) {
	fake := noopViewing(t)
	fake.playFn = func(_ context.Context, _, _ string, revision int64, key string) (viewing.PlaybackResult, error) {
		if revision != 3 {
			t.Errorf("revision = %d, want 3", revision)
		}
		if key != "" {
			t.Errorf("key = %q, want empty when no header is sent", key)
		}
		return viewing.PlaybackResult{State: samplePlayback()}, nil
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/play",
		`{"expectedRevision":3}`, "token-abc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp playbackResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "playing" || resp.Revision != 3 {
		t.Errorf("resp = %+v, want playing rev 3", resp)
	}
}

// The Idempotency-Key header is passed through to the service verbatim.
func TestPlayPassesIdempotencyKey(t *testing.T) {
	fake := noopViewing(t)
	var got string
	fake.playFn = func(_ context.Context, _, _ string, _ int64, key string) (viewing.PlaybackResult, error) {
		got = key
		return viewing.PlaybackResult{State: samplePlayback(), Replayed: true}, nil
	}
	mux := newTestServer(fake)

	rec := doWithHeaders(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/play",
		`{"expectedRevision":3}`, "token-abc", map[string]string{"Idempotency-Key": "  key-1  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got != "key-1" {
		t.Errorf("service key = %q, want trimmed %q", got, "key-1")
	}
}

func TestPlayIdempotencyConflict(t *testing.T) {
	fake := noopViewing(t)
	fake.playFn = func(context.Context, string, string, int64, string) (viewing.PlaybackResult, error) {
		return viewing.PlaybackResult{}, viewing.ErrIdempotencyConflict
	}
	mux := newTestServer(fake)

	rec := doWithHeaders(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/play",
		`{"expectedRevision":3}`, "token-abc", map[string]string{"Idempotency-Key": "k"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "idempotency_conflict" {
		t.Errorf("code = %q, want idempotency_conflict", code)
	}
}

func TestPlayConflictReturnsCurrentState(t *testing.T) {
	fake := noopViewing(t)
	current := samplePlayback()
	current.Revision = 7
	fake.playFn = func(context.Context, string, string, int64, string) (viewing.PlaybackResult, error) {
		return viewing.PlaybackResult{}, &viewing.PlaybackConflictError{Current: current}
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/play",
		`{"expectedRevision":3}`, "token-abc")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	var resp playbackConflictResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Error.Code != "playback_conflict" {
		t.Errorf("error code = %q, want playback_conflict", resp.Error.Code)
	}
	if resp.Current.Revision != 7 {
		t.Errorf("current revision = %d, want 7", resp.Current.Revision)
	}
}

func TestSeekPassesPosition(t *testing.T) {
	fake := noopViewing(t)
	fake.seekFn = func(_ context.Context, _, _ string, revision, positionMS int64, key string) (viewing.PlaybackResult, error) {
		if revision != 3 || positionMS != 90000 {
			t.Errorf("revision/position = %d/%d, want 3/90000", revision, positionMS)
		}
		if key != "seek-key" {
			t.Errorf("key = %q, want seek-key", key)
		}
		s := samplePlayback()
		s.PositionMS = positionMS
		return viewing.PlaybackResult{State: s}, nil
	}
	mux := newTestServer(fake)

	rec := doWithHeaders(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/seek",
		`{"expectedRevision":3,"positionMs":90000}`, "token-abc", map[string]string{"Idempotency-Key": "seek-key"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestSeekInvalidPosition(t *testing.T) {
	fake := noopViewing(t)
	fake.seekFn = func(context.Context, string, string, int64, int64, string) (viewing.PlaybackResult, error) {
		return viewing.PlaybackResult{}, viewing.ErrPlaybackPositionInvalid
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/seek",
		`{"expectedRevision":3,"positionMs":-1}`, "token-abc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_position" {
		t.Errorf("code = %q, want invalid_position", code)
	}
}

func TestPlaybackForbidden(t *testing.T) {
	fake := noopViewing(t)
	fake.pauseFn = func(context.Context, string, string, int64, string) (viewing.PlaybackResult, error) {
		return viewing.PlaybackResult{}, viewing.ErrForbidden
	}
	mux := newTestServer(fake)

	rec := do(t, mux, http.MethodPost,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback/pause",
		`{"expectedRevision":0}`, "token-abc")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestPlaybackRequiresAuth(t *testing.T) {
	mux := newTestServer(noopViewing(t))

	rec := do(t, mux, http.MethodGet,
		"/viewing-sessions/11111111-1111-1111-1111-111111111111/playback", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
