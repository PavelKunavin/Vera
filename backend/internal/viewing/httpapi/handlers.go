package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/viewing"
)

// createSessionRequest is the body of POST /viewing-sessions. The organiser is
// taken from the authenticated account, never from the body.
type createSessionRequest struct {
	RoomID                  string `json:"roomId"`
	ContentID               string `json:"contentId"`
	EpisodeID               string `json:"episodeId,omitempty"`
	Territory               string `json:"territory"`
	ExpectedViewers         int    `json:"expectedViewers,omitempty"`
	ExpectedDurationSeconds int    `json:"expectedDurationSeconds,omitempty"`
}

// linkPaymentRequest is the body of POST /viewing-sessions/{id}/payment.
type linkPaymentRequest struct {
	PaymentID string `json:"paymentId"`
}

// sessionResponse is the public view of a session.
type sessionResponse struct {
	ID            string           `json:"id"`
	RoomID        string           `json:"roomId"`
	ContentID     string           `json:"contentId"`
	ContentType   string           `json:"contentType"`
	EpisodeID     *string          `json:"episodeId,omitempty"`
	OrganizerID   string           `json:"organizerId"`
	Status        string           `json:"status"`
	Territory     string           `json:"territory"`
	PaymentID     *string          `json:"paymentId,omitempty"`
	License       *licenseResponse `json:"license"`
	CreatedAt     string           `json:"createdAt"`
	UpdatedAt     string           `json:"updatedAt"`
	StartedAt     *string          `json:"startedAt,omitempty"`
	WatchDeadline *string          `json:"watchDeadline,omitempty"`
	EndedAt       *string          `json:"endedAt,omitempty"`
	CancelledAt   *string          `json:"cancelledAt,omitempty"`
	ExpiredAt     *string          `json:"expiredAt,omitempty"`
}

// licenseResponse is the stored licence snapshot, exposed so a client can see
// the conditions a session runs under.
type licenseResponse struct {
	LicenseID                 string   `json:"licenseId"`
	TermsVersionID            string   `json:"termsVersionId"`
	Version                   int      `json:"version"`
	AllowsGroupViewing        bool     `json:"allowsGroupViewing"`
	MaxViewers                int      `json:"maxViewers"`
	MaxSessionDurationSeconds int      `json:"maxSessionDurationSeconds"`
	ValidFrom                 string   `json:"validFrom"`
	ValidUntil                string   `json:"validUntil,omitempty"`
	Territories               []string `json:"territories"`
	EffectiveAt               string   `json:"effectiveAt"`
}

// participantResponse is the public view of a participant.
type participantResponse struct {
	AccountID string  `json:"accountId"`
	Role      string  `json:"role"`
	State     string  `json:"state"`
	JoinedAt  string  `json:"joinedAt"`
	LeftAt    *string `json:"leftAt,omitempty"`
}

// sessionDetailsResponse is a session with its participants.
type sessionDetailsResponse struct {
	sessionResponse
	Participants []participantResponse `json:"participants"`
}

// sessionListResponse is the body of the room session list.
type sessionListResponse struct {
	Items  []sessionResponse `json:"items"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
}

// joinResponse is returned when a participant joins. "joined" is false when the
// caller was already an active participant.
type joinResponse struct {
	Participant participantResponse `json:"participant"`
	Joined      bool                `json:"joined"`
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatTime(*t)
	return &s
}

func sessionToResponse(s viewing.Session) sessionResponse {
	resp := sessionResponse{
		ID:            s.ID,
		RoomID:        s.RoomID,
		ContentID:     s.ContentID,
		ContentType:   string(s.ContentType),
		EpisodeID:     s.EpisodeID,
		OrganizerID:   s.OrganizerID,
		Status:        string(s.Status),
		Territory:     s.Territory,
		PaymentID:     s.PaymentID,
		CreatedAt:     formatTime(s.CreatedAt),
		UpdatedAt:     formatTime(s.UpdatedAt),
		StartedAt:     formatTimePtr(s.StartedAt),
		WatchDeadline: formatTimePtr(s.WatchDeadline),
		EndedAt:       formatTimePtr(s.EndedAt),
		CancelledAt:   formatTimePtr(s.CancelledAt),
		ExpiredAt:     formatTimePtr(s.ExpiredAt),
	}
	// A session created in the prototype mode without a licence has no snapshot:
	// the licence is reported as null, never as a zero-valued licence, so a
	// client can tell "no licence" from "a licence whose terms are zero".
	if s.License != nil {
		license := licenseResponse{
			LicenseID:                 s.License.LicenseID,
			TermsVersionID:            s.License.TermsVersionID,
			Version:                   s.License.Version,
			AllowsGroupViewing:        s.License.AllowsGroupViewing,
			MaxViewers:                s.License.MaxViewers,
			MaxSessionDurationSeconds: s.License.MaxSessionDurationSeconds,
			ValidFrom:                 formatTime(s.License.ValidFrom),
			Territories:               s.License.Territories,
			EffectiveAt:               formatTime(s.License.EffectiveAt),
		}
		if s.License.ValidUntil != nil {
			license.ValidUntil = formatTime(*s.License.ValidUntil)
		}
		resp.License = &license
	}
	return resp
}

func participantToResponse(p viewing.Participant) participantResponse {
	return participantResponse{
		AccountID: p.AccountID,
		Role:      string(p.Role),
		State:     string(p.State),
		JoinedAt:  formatTime(p.JoinedAt),
		LeftAt:    formatTimePtr(p.LeftAt),
	}
}

func (r *Router) handleCreateSession(w http.ResponseWriter, req *http.Request, accountID string) {
	var body createSessionRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	details, err := r.service.CreateSession(req.Context(), accountID, viewing.CreateSessionParams{
		RoomID:                  body.RoomID,
		ContentID:               body.ContentID,
		EpisodeID:               body.EpisodeID,
		Territory:               body.Territory,
		ExpectedViewers:         body.ExpectedViewers,
		ExpectedDurationSeconds: body.ExpectedDurationSeconds,
	})
	if err != nil {
		r.writeServiceError(w, req, "create session", err)
		return
	}

	writeJSON(w, r.logger, http.StatusCreated, sessionDetailsToResponse(details))
}

func (r *Router) handleGetSession(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	details, err := r.service.GetSession(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "get session", err)
		return
	}

	writeJSON(w, r.logger, http.StatusOK, sessionDetailsToResponse(details))
}

func (r *Router) handleListRoomSessions(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	limit, ok := parseNonNegativeInt(w, req, r.logger, "limit")
	if !ok {
		return
	}
	offset, ok := parseNonNegativeInt(w, req, r.logger, "offset")
	if !ok {
		return
	}

	sessions, page, err := r.service.ListRoomSessions(req.Context(), accountID, roomID, viewing.ListFilter{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		r.writeServiceError(w, req, "list room sessions", err)
		return
	}

	items := make([]sessionResponse, 0, len(sessions))
	for _, s := range sessions {
		items = append(items, sessionToResponse(s))
	}
	writeJSON(w, r.logger, http.StatusOK, sessionListResponse{
		Items:  items,
		Limit:  page.Limit,
		Offset: page.Offset,
	})
}

func (r *Router) handleJoin(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	participant, created, err := r.service.Join(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "join session", err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, r.logger, status, joinResponse{
		Participant: participantToResponse(participant),
		Joined:      created,
	})
}

func (r *Router) handleLeave(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	if err := r.service.Leave(req.Context(), accountID, sessionID); err != nil {
		r.writeServiceError(w, req, "leave session", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *Router) handleLinkPayment(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	var body linkPaymentRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}
	if strings.TrimSpace(body.PaymentID) == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_payment", "paymentId is required")
		return
	}

	session, err := r.service.LinkPayment(req.Context(), accountID, sessionID, body.PaymentID)
	if err != nil {
		r.writeServiceError(w, req, "link payment", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, sessionToResponse(session))
}

func (r *Router) handleConfirmPayment(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	session, err := r.service.ConfirmPayment(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "confirm payment", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, sessionToResponse(session))
}

func (r *Router) handleStart(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	session, err := r.service.Start(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "start session", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, sessionToResponse(session))
}

func (r *Router) handleEnd(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	session, err := r.service.End(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "end session", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, sessionToResponse(session))
}

func (r *Router) handleCancel(w http.ResponseWriter, req *http.Request, accountID string) {
	sessionID := req.PathValue("session_id")

	session, err := r.service.Cancel(req.Context(), accountID, sessionID)
	if err != nil {
		r.writeServiceError(w, req, "cancel session", err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, sessionToResponse(session))
}

func sessionDetailsToResponse(d viewing.SessionDetails) sessionDetailsResponse {
	participants := make([]participantResponse, 0, len(d.Participants))
	for _, p := range d.Participants {
		participants = append(participants, participantToResponse(p))
	}
	return sessionDetailsResponse{
		sessionResponse: sessionToResponse(d.Session),
		Participants:    participants,
	}
}

// writeServiceError maps the viewing service's sentinel errors to stable HTTP
// status codes and the uniform error envelope.
func (r *Router) writeServiceError(w http.ResponseWriter, req *http.Request, op string, err error) {
	switch {
	case errors.Is(err, viewing.ErrNotFound):
		writeError(w, r.logger, http.StatusNotFound, "not_found", "viewing session not found")
	case errors.Is(err, viewing.ErrInvalidInput):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_input", "request is not valid")
	case errors.Is(err, viewing.ErrRoomAccessDenied):
		writeError(w, r.logger, http.StatusForbidden, "room_access_denied",
			"you do not have access to the cinema room")
	case errors.Is(err, viewing.ErrContentUnavailable):
		writeError(w, r.logger, http.StatusNotFound, "content_unavailable", "content is not available")
	case errors.Is(err, viewing.ErrLicenseUnavailable):
		writeError(w, r.logger, http.StatusUnprocessableEntity, "license_unavailable",
			"content is not licensed for this session")
	case errors.Is(err, viewing.ErrForbidden):
		writeError(w, r.logger, http.StatusForbidden, "forbidden", "operation not permitted")
	case errors.Is(err, viewing.ErrParticipantLimit):
		writeError(w, r.logger, http.StatusConflict, "participant_limit",
			"the session has reached its participant limit")
	case errors.Is(err, viewing.ErrSessionNotJoinable):
		writeError(w, r.logger, http.StatusConflict, "session_not_joinable",
			"the session does not accept participants")
	case errors.Is(err, viewing.ErrOrganizerCannotLeave):
		writeError(w, r.logger, http.StatusConflict, "organizer_cannot_leave",
			"the organiser cannot leave the session")
	case errors.Is(err, viewing.ErrInvalidTransition):
		writeError(w, r.logger, http.StatusConflict, "invalid_transition",
			"the session cannot move to that state")
	case errors.Is(err, viewing.ErrPaymentNotLinked):
		writeError(w, r.logger, http.StatusConflict, "payment_not_linked",
			"no payment is linked to the session")
	case errors.Is(err, viewing.ErrPaymentMismatch):
		writeError(w, r.logger, http.StatusConflict, "payment_mismatch",
			"the payment does not belong to this session or payer")
	case errors.Is(err, viewing.ErrPaymentNotPaid):
		writeError(w, r.logger, http.StatusConflict, "payment_not_paid",
			"the payment is not confirmed as paid")
	case errors.Is(err, viewing.ErrSessionExpired):
		writeError(w, r.logger, http.StatusConflict, "session_expired", "the session has expired")
	case errors.Is(err, viewing.ErrPlaybackUnavailable):
		writeError(w, r.logger, http.StatusConflict, "playback_unavailable",
			"playback is not available for this session")
	case errors.Is(err, viewing.ErrPlaybackPositionInvalid):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_position",
			"the playback position is invalid")
	case errors.Is(err, viewing.ErrIdempotencyConflict):
		writeError(w, r.logger, http.StatusConflict, "idempotency_conflict",
			"the idempotency key was reused with different parameters")
	case errors.Is(err, viewing.ErrPlaybackConflict):
		// Reached only if a conflict was not handled with the current state
		// above; kept for safety.
		writeError(w, r.logger, http.StatusConflict, "playback_conflict",
			"the playback revision does not match the current state")
	default:
		r.logger.ErrorContext(req.Context(), op+" failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// parseNonNegativeInt reads an optional query parameter as a non-negative
// integer. An absent parameter yields 0 (meaning "use the default"). A
// non-integer, negative or overflowing value yields a 400 and reports false.
func parseNonNegativeInt(w http.ResponseWriter, req *http.Request, logger *slog.Logger, name string) (int, bool) {
	raw := strings.TrimSpace(req.URL.Query().Get(name))
	if raw == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		writeError(w, logger, http.StatusBadRequest, "invalid_query", name+" must be a non-negative integer")
		return 0, false
	}
	return int(n), true
}
