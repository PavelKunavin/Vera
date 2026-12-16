package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
)

// store holds the SQL queries owned by the chat module. It is unexported so
// that other modules cannot bypass the Service and reach the table directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// messageColumns is the column list shared by the message queries, kept in one
// place so scanning stays in sync.
const messageColumns = `id, room_id, sender_id, client_message_id, content, created_at`

// scanMessage reads one message row in the order of messageColumns.
func scanMessage(row pgx.Row) (Message, error) {
	var m Message
	err := row.Scan(&m.ID, &m.RoomID, &m.SenderID, &m.ClientMessageID, &m.Content, &m.CreatedAt)
	if err != nil {
		return Message{}, err
	}
	return m, nil
}

// insertMessage records a message, making a retried send safe, and publishes a
// chat.message.created event to the outbox in the same transaction.
//
// The (room_id, sender_id, client_message_id) unique index is what makes this
// idempotent: the insert is attempted with ON CONFLICT DO NOTHING, so a retry
// that reaches the database after the original commit inserts nothing and the
// existing row is returned instead. When the existing row's content differs
// from the one just sent, the key was reused for a different message and the
// call is a conflict. Because the conflict is resolved by the database, a
// concurrent retry with the same key collapses to a single message even under a
// race.
//
// The message insert and the outbox append share one transaction, so an event
// is stored exactly when its message is; a retried send that inserts nothing
// publishes no second event. The equality of event and message is what lets the
// realtime transport be best-effort without losing committed history.
func (s *store) insertMessage(ctx context.Context, roomID, senderID, clientMessageID, content string) (Message, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Message{}, false, fmt.Errorf("begin insert message transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const insertQ = `
INSERT INTO chat_messages (room_id, sender_id, client_message_id, content)
VALUES ($1, $2, $3, $4)
ON CONFLICT (room_id, sender_id, client_message_id) DO NOTHING
RETURNING ` + messageColumns

	msg, err := scanMessage(tx.QueryRow(ctx, insertQ, roomID, senderID, clientMessageID, content))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			// No conflict was possible (the conflict target was not hit), so
			// this is a genuine failure: an unknown sender account, for
			// example.
			if isForeignKeyViolation(err) {
				return Message{}, false, fmt.Errorf("insert message: unknown sender account")
			}
			return Message{}, false, fmt.Errorf("insert message: %w", err)
		}

		// The key already exists: the message was already stored by an earlier
		// (or concurrent) send. Return the original when the content matches;
		// otherwise the key was reused for different content. In both cases
		// nothing is inserted, so no event is published and the transaction is
		// rolled back.
		existing, gerr := s.getMessageByClientKeyTx(ctx, tx, roomID, senderID, clientMessageID)
		if gerr != nil {
			return Message{}, false, gerr
		}
		if existing.Content != content {
			return Message{}, false, errIdempotencyClash
		}
		return existing, true, nil
	}

	// Publish the event in the same transaction as the message. The payload
	// carries only what a client needs to render the message; it contains no
	// secrets and no authentication data.
	if err := s.publishMessageCreated(ctx, tx, msg); err != nil {
		return Message{}, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Message{}, false, fmt.Errorf("commit insert message transaction: %w", err)
	}
	return msg, false, nil
}

// messageCreatedEventType is the outbox event type published for a new message.
const messageCreatedEventType = "chat.message.created"

// messageCreatedPayload is the event body for a new chat message. It mirrors the
// public message fields a client needs, and carries nothing secret.
type messageCreatedPayload struct {
	ID              string    `json:"id"`
	RoomID          string    `json:"roomId"`
	SenderID        string    `json:"senderId"`
	ClientMessageID string    `json:"clientMessageId"`
	Content         string    `json:"content"`
	CreatedAt       time.Time `json:"createdAt"`
}

// publishMessageCreated appends the chat.message.created event to the outbox in
// the caller's transaction. The topic is the room channel the realtime module
// routes on.
func (s *store) publishMessageCreated(ctx context.Context, tx pgx.Tx, msg Message) error {
	payload, err := json.Marshal(messageCreatedPayload{
		ID:              msg.ID,
		RoomID:          msg.RoomID,
		SenderID:        msg.SenderID,
		ClientMessageID: msg.ClientMessageID,
		Content:         msg.Content,
		CreatedAt:       msg.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("marshal message created event: %w", err)
	}

	_, err = outbox.Append(ctx, tx, outbox.AppendParams{
		Topic:   "room:" + msg.RoomID,
		Type:    messageCreatedEventType,
		Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("publish message created event: %w", err)
	}
	return nil
}

// getMessageByClientKeyTx returns the message a (room, sender, key) triple
// identifies inside a transaction, or errRowNotFound.
func (s *store) getMessageByClientKeyTx(ctx context.Context, tx pgx.Tx, roomID, senderID, clientMessageID string) (Message, error) {
	const q = `
SELECT ` + messageColumns + `
FROM chat_messages
WHERE room_id = $1 AND sender_id = $2 AND client_message_id = $3`

	msg, err := scanMessage(tx.QueryRow(ctx, q, roomID, senderID, clientMessageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, errRowNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("get message by client key: %w", err)
	}
	return msg, nil
}

// listHistory returns one page of a room's messages, newest first, plus whether
// an older message exists. When before is non-nil the page contains the
// messages strictly older than that cursor; otherwise it is the newest page.
// The (created_at, id) row comparison is the stable order shared with the
// cursor, so paging never skips or duplicates a message. limit+1 rows are
// fetched so the caller can tell whether more history exists.
func (s *store) listHistory(ctx context.Context, roomID string, before *cursor, limit int) ([]Message, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if before == nil {
		const q = `
SELECT ` + messageColumns + `
FROM chat_messages
WHERE room_id = $1
ORDER BY created_at DESC, id DESC
LIMIT $2`
		rows, err = s.pool.Query(ctx, q, roomID, limit+1)
	} else {
		const q = `
SELECT ` + messageColumns + `
FROM chat_messages
WHERE room_id = $1 AND (created_at, id) < ($2, $3)
ORDER BY created_at DESC, id DESC
LIMIT $4`
		rows, err = s.pool.Query(ctx, q, roomID, before.createdAt, before.id, limit+1)
	}
	if err != nil {
		return nil, fmt.Errorf("list history: %w", err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list history: %w", err)
	}
	return out, nil
}
