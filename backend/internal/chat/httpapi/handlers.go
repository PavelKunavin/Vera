package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/chat"
)

// sendMessageRequest is the body of POST /cinema-rooms/{room_id}/messages. The
// sender is taken from the authenticated account, never from the body.
type sendMessageRequest struct {
	ClientMessageID string `json:"clientMessageId"`
	Content         string `json:"content"`
}

// messageResponse is the public view of a message.
type messageResponse struct {
	ID              string `json:"id"`
	RoomID          string `json:"roomId"`
	SenderID        string `json:"senderId"`
	ClientMessageID string `json:"clientMessageId"`
	Content         string `json:"content"`
	CreatedAt       string `json:"createdAt"`
}

// sendMessageResponse is returned when a message is sent. "replayed" is true
// when the idempotency key matched an earlier send, so the client knows the
// returned message is the original and not a new duplicate.
type sendMessageResponse struct {
	Message  messageResponse `json:"message"`
	Replayed bool            `json:"replayed"`
}

// historyResponse is one page of a room's history. Messages are in
// chronological order; nextCursor, when present, fetches the next, older page.
type historyResponse struct {
	Messages   []messageResponse `json:"messages"`
	NextCursor string            `json:"nextCursor,omitempty"`
	HasMore    bool              `json:"hasMore"`
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func messageToResponse(m chat.Message) messageResponse {
	return messageResponse{
		ID:              m.ID,
		RoomID:          m.RoomID,
		SenderID:        m.SenderID,
		ClientMessageID: m.ClientMessageID,
		Content:         m.Content,
		CreatedAt:       formatTime(m.CreatedAt),
	}
}

func (r *Router) handleSend(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	var body sendMessageRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	result, err := r.service.Send(req.Context(), accountID, chat.SendParams{
		RoomID:          roomID,
		ClientMessageID: body.ClientMessageID,
		Content:         body.Content,
	})
	if err != nil {
		r.writeServiceError(w, req, "send message", err)
		return
	}

	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}
	writeJSON(w, r.logger, status, sendMessageResponse{
		Message:  messageToResponse(result.Message),
		Replayed: result.Replayed,
	})
}

func (r *Router) handleHistory(w http.ResponseWriter, req *http.Request, accountID string) {
	roomID := req.PathValue("room_id")

	limit, ok := parseLimit(w, req, r.logger)
	if !ok {
		return
	}

	page, err := r.service.History(req.Context(), accountID, chat.HistoryParams{
		RoomID: roomID,
		Before: req.URL.Query().Get("before"),
		Limit:  limit,
	})
	if err != nil {
		r.writeServiceError(w, req, "read history", err)
		return
	}

	messages := make([]messageResponse, 0, len(page.Messages))
	for _, m := range page.Messages {
		messages = append(messages, messageToResponse(m))
	}
	writeJSON(w, r.logger, http.StatusOK, historyResponse{
		Messages:   messages,
		NextCursor: page.NextCursor,
		HasMore:    page.HasMore,
	})
}

// writeServiceError maps the chat service's sentinel errors to stable HTTP
// status codes and the uniform error envelope. A non-member and a missing room
// both map to 404, so room existence is not disclosed.
func (r *Router) writeServiceError(w http.ResponseWriter, req *http.Request, op string, err error) {
	switch {
	case errors.Is(err, chat.ErrNotFound):
		writeError(w, r.logger, http.StatusNotFound, "not_found", "cinema room not found")
	case errors.Is(err, chat.ErrInvalidInput):
		writeError(w, r.logger, http.StatusBadRequest, "invalid_input", "request is not valid")
	case errors.Is(err, chat.ErrIdempotencyConflict):
		writeError(w, r.logger, http.StatusConflict, "idempotency_conflict",
			"the idempotency key was already used with different content")
	default:
		r.logger.ErrorContext(req.Context(), op+" failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}
