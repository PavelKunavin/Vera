package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// playbackCommandRequest is the body of the play, pause and seek commands. The
// revision is the version of the playback state the client believes is current;
// it is required, so a stale or replayed command is refused rather than applied.
type playbackCommandRequest struct {
	ExpectedRevision int64 `json:"expectedRevision"`
}

// seekRequest is the body of the seek command: it adds the target position.
type seekRequest struct {
	ExpectedRevision int64 `json:"expectedRevision"`
	PositionMS       int64 `json:"positionMs"`
}

// playbackResponse is the public view of playback state returned by a command.
// It carries the server time and the expected position at that time, so a client
// can synchronise without trusting the device clock.
type playbackResponse struct {
	SessionID          string `json:"sessionId"`
	Status             string `json:"status"`
	PositionMS         int64  `json:"positionMs"`
	UpdatedAt          string `json:"updatedAt"`
	ServerTime         string `json:"serverTime"`
	ExpectedPositionMS int64  `json:"expectedPositionMs"`
	Revision           int64  `json:"revision"`
	ControllerID       string `json:"controllerId"`
}

// playbackSnapshotResponse is the body of GET .../playback.
type playbackSnapshotResponse struct {
	playbackResponse
}

// playbackConflictResponse is returned with 409 when the expected revision does
// not match the current one. It carries the current state so the client can
// resynchronise instead of retrying blindly.
type playbackConflictResponse struct {
	Error   errorBody        `json:"error"`
	Current playbackResponse `json:"current"`
}

func playbackToResponse(s viewing.PlaybackState, serverTime string, expected int64) playbackResponse {
	return playbackResponse{
		SessionID:          s.SessionID,
		Status:             string(s.Status),
		PositionMS:         s.PositionMS,
		UpdatedAt:          formatTime(s.UpdatedAt),
		ServerTime:         serverTime,
		ExpectedPositionMS: expected,
		Revision:           s.Revision,
		ControllerID:       s.ControllerID,
	}
}

// handleGetPlayback returns the authoritative playback snapshot.
func (r *Router) handleGetPlayback(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	snapshot, err := r.service.PlaybackSnapshot(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "get playback", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, playbackSnapshotResponse{
		playbackResponse: playbackToResponse(
			snapshot.State,
			formatTime(snapshot.ServerTime),
			snapshot.ExpectedPositionMS,
		),
	})
}

// handlePlay starts playback.
func (r *Router) handlePlay(w http.ResponseWriter, req *http.Request, accountID string) {
	var body playbackCommandRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}
	sessionID := req.PathValue("session_id")

	result, err := r.service.Play(req.Context(), accountID, sessionID, body.ExpectedRevision, idempotencyKey(req))
	if err != nil {
		if current, ok := isPlaybackConflict(err); ok {
			r.writePlaybackConflict(w, current, formatTime(current.UpdatedAt), current.PositionMS)
			return
		}
		r.writeServiceError(w, req, "play", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, r.playbackStateResponse(result.State))
}

// handlePause stops playback.
func (r *Router) handlePause(w http.ResponseWriter, req *http.Request, accountID string) {
	var body playbackCommandRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}
	sessionID := req.PathValue("session_id")

	result, err := r.service.Pause(req.Context(), accountID, sessionID, body.ExpectedRevision, idempotencyKey(req))
	if err != nil {
		if current, ok := isPlaybackConflict(err); ok {
			r.writePlaybackConflict(w, current, formatTime(current.UpdatedAt), current.PositionMS)
			return
		}
		r.writeServiceError(w, req, "pause", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, r.playbackStateResponse(result.State))
}

// handleSeek moves playback to an absolute position.
func (r *Router) handleSeek(w http.ResponseWriter, req *http.Request, accountID string) {
	var body seekRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}
	sessionID := req.PathValue("session_id")

	result, err := r.service.Seek(req.Context(), accountID, sessionID, body.ExpectedRevision, body.PositionMS, idempotencyKey(req))
	if err != nil {
		if current, ok := isPlaybackConflict(err); ok {
			r.writePlaybackConflict(w, current, formatTime(current.UpdatedAt), current.PositionMS)
			return
		}
		r.writeServiceError(w, req, "seek", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, r.playbackStateResponse(result.State))
}

// idempotencyKey reads the optional Idempotency-Key request header. An absent
// or empty header means the command is an ordinary one governed by
// expectedRevision alone; a non-empty value makes the command replayable.
func idempotencyKey(req *http.Request) string {
	return strings.TrimSpace(req.Header.Get("Idempotency-Key"))
}

// playbackStateResponse renders an accepted command's resulting state. The
// server time and expected position are derived from the stored state, so a
// client always has a coherent anchor.
func (r *Router) playbackStateResponse(state viewing.PlaybackState) playbackResponse {
	serverTime := formatTime(state.UpdatedAt)
	expected := state.PositionMS
	return playbackToResponse(state, serverTime, expected)
}

// writePlaybackConflict writes a 409 with the current state, so the client can
// resynchronise. It is used instead of the generic error path because the
// conflict body is not the uniform error envelope alone.
func (r *Router) writePlaybackConflict(w http.ResponseWriter, current viewing.PlaybackState, serverTime string, expected int64) {
	body := playbackConflictResponse{
		Error:   errorBody{Code: "playback_conflict", Message: "the playback revision does not match the current state"},
		Current: playbackToResponse(current, serverTime, expected),
	}
	writeJSON(w, r.logger, http.StatusConflict, body)
}

// isPlaybackConflict extracts the current state from a playback conflict error
// and reports whether err is one.
func isPlaybackConflict(err error) (viewing.PlaybackState, bool) {
	var conflict *viewing.PlaybackConflictError
	if errors.As(err, &conflict) {
		return conflict.Current, true
	}
	return viewing.PlaybackState{}, false
}
