package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
)

// createRoomRequest is the body of POST /cinema-rooms.
type createRoomRequest struct {
	Name string `json:"name"`
}

// joinRequest is the body of POST /cinema-room-invites/join.
type joinRequest struct {
	Code string `json:"code"`
}

// roomResponse is the public view of a room.
type roomResponse struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	OwnerID           string  `json:"ownerId"`
	CreatedAt         string  `json:"createdAt"`
	SelectedContentID *string `json:"selectedContentId,omitempty"`
	SelectionVersion  int64   `json:"selectionVersion"`
	SelectedAt        *string `json:"selectedAt,omitempty"`
}

// setSelectionRequest is the body of PUT /cinema-rooms/{room_id}/selection. A
// null or omitted contentId clears the selection.
type setSelectionRequest struct {
	ContentID *string `json:"contentId"`
}

// setFilmManagerRequest is the body of PUT /cinema-rooms/{room_id}/film-manager.
// The account to make the film manager is taken from the body, never the path,
// because it is a delegation the owner chooses.
type setFilmManagerRequest struct {
	AccountID string `json:"accountId"`
}

// roomSummaryResponse is a room plus the caller's role, as returned by the
// room list.
type roomSummaryResponse struct {
	roomResponse
	Role string `json:"role"`
}

// memberResponse is a room member with their role. Email is included when the
// account directory is wired; it is the member's address, shown only to
// members of the same room.
type memberResponse struct {
	AccountID string `json:"accountId"`
	Role      string `json:"role"`
	Email     string `json:"email,omitempty"`
	JoinedAt  string `json:"joinedAt"`
}

// roomDetailsResponse is a room with its members.
type roomDetailsResponse struct {
	roomResponse
	Members []memberResponse `json:"members"`
}

// inviteResponse is returned when an invite is created. The raw code is only
// ever sent here, in response to the request that created it.
type inviteResponse struct {
	InviteID  string `json:"inviteId"`
	RoomID    string `json:"roomId"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expiresAt"`
}

// joinedRoomResponse is returned after joining by invite. "joined" is false
// when the caller was already a member.
type joinedRoomResponse struct {
	roomResponse
	Joined bool `json:"joined"`
}

func roomToResponse(r cinemaroom.Room) roomResponse {
	resp := roomResponse{
		ID:                r.ID,
		Name:              r.Name,
		OwnerID:           r.OwnerID,
		CreatedAt:         r.CreatedAt.UTC().Format(time.RFC3339),
		SelectedContentID: r.SelectedContentID,
		SelectionVersion:  r.SelectionVersion,
	}
	if r.SelectedAt != nil {
		s := r.SelectedAt.UTC().Format(time.RFC3339)
		resp.SelectedAt = &s
	}
	return resp
}

func (r *Router) handleCreateRoom(w http.ResponseWriter, req *http.Request, accountID string) {
	var body createRoomRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	room, err := r.service.CreateRoom(req.Context(), accountID, body.Name)
	if err != nil {
		if errors.Is(err, cinemaroom.ErrInvalidName) {
			writeError(w, r.logger, http.StatusBadRequest, "invalid_name",
				"room name must not be empty and must not exceed 100 characters")
			return
		}
		r.logger.ErrorContext(req.Context(), "create room failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	writeJSON(w, r.logger, http.StatusCreated, roomToResponse(room))
}

func (r *Router) handleListRooms(w http.ResponseWriter, req *http.Request, accountID string) {
	rooms, err := r.service.ListRooms(req.Context(), accountID)
	if err != nil {
		r.logger.ErrorContext(req.Context(), "list rooms failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	out := make([]roomSummaryResponse, 0, len(rooms))
	for _, rs := range rooms {
		out = append(out, roomSummaryResponse{
			roomResponse: roomToResponse(rs.Room),
			Role:         string(rs.Role),
		})
	}
	writeJSON(w, r.logger, http.StatusOK, map[string]any{"rooms": out})
}

func (r *Router) handleGetRoom(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	details, err := r.service.GetRoom(req.Context(), accountID, roomID)
	if err != nil {
		if errors.Is(err, cinemaroom.ErrNotFound) {
			writeError(w, r.logger, http.StatusNotFound, "not_found", "cinema room not found")
			return
		}
		r.logger.ErrorContext(req.Context(), "get room failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	emails := r.memberEmails(req, details.Members)

	members := make([]memberResponse, 0, len(details.Members))
	for _, m := range details.Members {
		members = append(members, memberResponse{
			AccountID: m.AccountID,
			Role:      string(m.Role),
			Email:     emails[m.AccountID],
			JoinedAt:  m.CreatedAt.UTC().Format(time.RFC3339),
		})
	}

	writeJSON(w, r.logger, http.StatusOK, roomDetailsResponse{
		roomResponse: roomToResponse(details.Room),
		Members:      members,
	})
}

// memberEmails resolves the email of each member through the optional account
// directory. It is best-effort: a directory failure (or an unwired directory)
// yields an empty map, so the room response is still returned with member ids
// and roles. Email is a presentation nicety, never a precondition for reading a
// room, so a directory outage must not fail the request.
func (r *Router) memberEmails(req *http.Request, members []cinemaroom.Member) map[string]string {
	if r.directory == nil || len(members) == 0 {
		return nil
	}
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.AccountID)
	}
	emails, err := r.directory.EmailsByIDs(req.Context(), ids)
	if err != nil {
		r.logger.WarnContext(req.Context(), "resolve member emails failed", "error", err)
		return nil
	}
	return emails
}

func (r *Router) handleCreateInvite(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	invite, err := r.service.CreateInvite(req.Context(), accountID, roomID)
	if err != nil {
		switch {
		case errors.Is(err, cinemaroom.ErrNotFound):
			writeError(w, r.logger, http.StatusNotFound, "not_found", "cinema room not found")
		case errors.Is(err, cinemaroom.ErrForbidden):
			writeError(w, r.logger, http.StatusForbidden, "forbidden", "only the room owner can create invites")
		default:
			r.logger.ErrorContext(req.Context(), "create invite failed", "error", err)
			writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		}
		return
	}

	writeJSON(w, r.logger, http.StatusCreated, inviteResponse{
		InviteID:  invite.ID,
		RoomID:    invite.RoomID,
		Code:      invite.Code,
		ExpiresAt: invite.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (r *Router) handleJoinByInvite(w http.ResponseWriter, req *http.Request, accountID string) {
	var body joinRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}
	if body.Code == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_code", "invite code is required")
		return
	}

	room, created, err := r.service.JoinByInvite(req.Context(), accountID, body.Code)
	if err != nil {
		if errors.Is(err, cinemaroom.ErrInvalidInvite) {
			writeError(w, r.logger, http.StatusNotFound, "invalid_invite", "invite is invalid or expired")
			return
		}
		r.logger.ErrorContext(req.Context(), "join by invite failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	writeJSON(w, r.logger, http.StatusOK, joinedRoomResponse{
		roomResponse: roomToResponse(room),
		Joined:       created,
	})
}

func (r *Router) handleSetSelection(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	var body setSelectionRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	room, err := r.service.SetSelection(req.Context(), accountID, roomID, body.ContentID)
	if err != nil {
		switch {
		case errors.Is(err, cinemaroom.ErrNotFound):
			writeError(w, r.logger, http.StatusNotFound, "not_found", "cinema room not found")
		case errors.Is(err, cinemaroom.ErrForbidden):
			writeError(w, r.logger, http.StatusForbidden, "forbidden", "only the room owner can change the selection")
		case errors.Is(err, cinemaroom.ErrContentUnavailable):
			writeError(w, r.logger, http.StatusNotFound, "content_unavailable", "content is not available")
		case errors.Is(err, cinemaroom.ErrLicenseUnavailable):
			writeError(w, r.logger, http.StatusUnprocessableEntity, "license_unavailable",
				"content is not licensed for shared viewing")
		case errors.Is(err, cinemaroom.ErrSessionActive):
			writeError(w, r.logger, http.StatusConflict, "session_active",
				"the selection cannot be changed while a viewing session is in progress")
		default:
			r.logger.ErrorContext(req.Context(), "set selection failed", "error", err)
			writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		}
		return
	}

	writeJSON(w, r.logger, http.StatusOK, roomToResponse(room))
}

// handleSetFilmManager makes a room member the film manager. Only the owner may
// do so; the target must be a member and not the owner. The response is the
// updated member.
func (r *Router) handleSetFilmManager(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	var body setFilmManagerRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}
	if strings.TrimSpace(body.AccountID) == "" {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_account", "accountId is required")
		return
	}

	member, err := r.service.SetFilmManager(req.Context(), accountID, roomID, body.AccountID)
	if err != nil {
		r.writeFilmManagerError(w, req, err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, memberToResponse(member, ""))
}

// handleRevokeFilmManager returns the film manager to a regular member. Only the
// owner may do so.
func (r *Router) handleRevokeFilmManager(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")
	targetID := req.PathValue("account_id")

	member, err := r.service.RevokeFilmManager(req.Context(), accountID, roomID, targetID)
	if err != nil {
		r.writeFilmManagerError(w, req, err)
		return
	}
	writeJSON(w, r.logger, http.StatusOK, memberToResponse(member, ""))
}

// writeFilmManagerError maps the film-manager sentinel errors to stable status
// codes.
func (r *Router) writeFilmManagerError(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, cinemaroom.ErrNotFound):
		writeError(w, r.logger, http.StatusNotFound, "not_found", "cinema room not found")
	case errors.Is(err, cinemaroom.ErrMemberNotFound):
		writeError(w, r.logger, http.StatusNotFound, "member_not_found", "the account is not a member of this room")
	case errors.Is(err, cinemaroom.ErrForbidden):
		writeError(w, r.logger, http.StatusForbidden, "forbidden", "only the room owner can assign the film manager")
	case errors.Is(err, cinemaroom.ErrNotDelegatable):
		writeError(w, r.logger, http.StatusUnprocessableEntity, "not_delegatable", "that member cannot be the film manager")
	default:
		r.logger.ErrorContext(req.Context(), "film manager operation failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// memberToResponse renders a member with its role. The email is filled in by the
// caller when it is known (the member list resolves it in bulk); a single member
// response keeps just id, role and join time.
func memberToResponse(m cinemaroom.Member, email string) memberResponse {
	return memberResponse{
		AccountID: m.AccountID,
		Role:      string(m.Role),
		Email:     email,
		JoinedAt:  m.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (r *Router) handleLeaveRoom(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	err := r.service.LeaveRoom(req.Context(), accountID, roomID)
	if err != nil {
		switch {
		case errors.Is(err, cinemaroom.ErrOwnerCannotLeave):
			writeError(w, r.logger, http.StatusConflict, "owner_cannot_leave",
				"the room owner cannot leave the room")
		default:
			r.logger.ErrorContext(req.Context(), "leave room failed", "error", err)
			writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		}
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
