package cinemaroom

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

// store holds the SQL queries owned by the cinemaroom module. It is unexported
// so that other modules cannot bypass the Service and reach the tables
// directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

// roomColumns is the column list shared by the room queries, kept in one place
// so scanning stays in sync.
const roomColumns = `id, name, owner_id, created_at, selected_content_id, selection_version, selected_at`

// createRoomWithOwner inserts a room and its owner membership inside a single
// transaction, so a room can never exist without its owner as a member and a
// failure leaves neither row behind. The transaction is rolled back on any
// error.
func (s *store) createRoomWithOwner(ctx context.Context, name, ownerID string) (Room, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Room{}, fmt.Errorf("begin create room transaction: %w", err)
	}
	// Rollback is a no-op after a successful Commit, so it is safe to defer.
	defer func() { _ = tx.Rollback(ctx) }()

	const roomQ = `
INSERT INTO cinema_rooms (name, owner_id)
VALUES ($1, $2)
RETURNING ` + roomColumns

	var room Room
	if err := tx.QueryRow(ctx, roomQ, name, ownerID).
		Scan(&room.ID, &room.Name, &room.OwnerID, &room.CreatedAt,
			&room.SelectedContentID, &room.SelectionVersion, &room.SelectedAt); err != nil {
		return Room{}, fmt.Errorf("create room: %w", err)
	}

	const memberQ = `
INSERT INTO cinema_room_members (room_id, account_id, role)
VALUES ($1, $2, $3)`
	if _, err := tx.Exec(ctx, memberQ, room.ID, ownerID, string(RoleOwner)); err != nil {
		return Room{}, fmt.Errorf("create owner membership: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Room{}, fmt.Errorf("commit create room transaction: %w", err)
	}
	return room, nil
}

// listRoomsForAccount returns every room the account is a member of, together
// with the account's role in each room. The order is stable (creation time,
// then id) so responses are deterministic.
func (s *store) listRoomsForAccount(ctx context.Context, accountID string) ([]RoomSummary, error) {
	const q = `
SELECT r.id, r.name, r.owner_id, r.created_at, r.selected_content_id, r.selection_version, r.selected_at, m.role
FROM cinema_room_members m
JOIN cinema_rooms r ON r.id = m.room_id
WHERE m.account_id = $1
ORDER BY r.created_at, r.id`

	rows, err := s.pool.Query(ctx, q, accountID)
	if err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	defer rows.Close()

	var out []RoomSummary
	for rows.Next() {
		var rs RoomSummary
		var role string
		if err := rows.Scan(
			&rs.ID, &rs.Name, &rs.OwnerID, &rs.CreatedAt,
			&rs.SelectedContentID, &rs.SelectionVersion, &rs.SelectedAt, &role,
		); err != nil {
			return nil, fmt.Errorf("scan room summary: %w", err)
		}
		rs.Role = Role(role)
		out = append(out, rs)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	return out, nil
}

// getRoomForMember returns a room together with the caller's role, but only if
// the caller is a member. A non-member (or a missing room) yields
// errRoomNotFound, so the two cases are indistinguishable to the caller.
func (s *store) getRoomForMember(ctx context.Context, roomID, accountID string) (Room, Role, error) {
	const q = `
SELECT r.id, r.name, r.owner_id, r.created_at, r.selected_content_id, r.selection_version, r.selected_at, m.role
FROM cinema_rooms r
JOIN cinema_room_members m ON m.room_id = r.id AND m.account_id = $2
WHERE r.id = $1`

	var (
		room Room
		role string
	)
	err := s.pool.QueryRow(ctx, q, roomID, accountID).
		Scan(&room.ID, &room.Name, &room.OwnerID, &room.CreatedAt,
			&room.SelectedContentID, &room.SelectionVersion, &room.SelectedAt, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Room{}, "", errRoomNotFound
	}
	if err != nil {
		return Room{}, "", fmt.Errorf("get room for member: %w", err)
	}
	return room, Role(role), nil
}

// listMembers returns the members of a room, ordered deterministically.
func (s *store) listMembers(ctx context.Context, roomID string) ([]Member, error) {
	const q = `
SELECT account_id, role, created_at
FROM cinema_room_members
WHERE room_id = $1
ORDER BY created_at, account_id`

	rows, err := s.pool.Query(ctx, q, roomID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer rows.Close()

	var out []Member
	for rows.Next() {
		var m Member
		var role string
		if err := rows.Scan(&m.AccountID, &role, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		m.Role = Role(role)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	return out, nil
}

// createInvite stores an invite for a room and returns it. Only the hash of
// the code is persisted; the raw code is returned to the caller by the Service.
func (s *store) createInvite(ctx context.Context, roomID, createdBy, codeHash string, expiresAt time.Time) (Invite, error) {
	const q = `
INSERT INTO cinema_room_invites (room_id, code_hash, created_by, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING id, room_id, created_at, expires_at`

	var inv Invite
	if err := s.pool.QueryRow(ctx, q, roomID, codeHash, createdBy, expiresAt).
		Scan(&inv.ID, &inv.RoomID, &inv.CreatedAt, &inv.ExpiresAt); err != nil {
		return Invite{}, fmt.Errorf("create invite: %w", err)
	}
	return inv, nil
}

// joinByInvite validates an invite code and adds the account as a regular
// member of the invited room, all inside one transaction.
//
// The invite row is locked FOR UPDATE while it is validated and the membership
// is inserted, so concurrent attempts with the same code serialise instead of
// racing. The membership insert uses ON CONFLICT DO NOTHING: a user who is
// already a member (including the owner) is not duplicated and keeps the role
// they already have. It returns the room, the caller's resulting role and
// whether a new membership row was created.
func (s *store) joinByInvite(ctx context.Context, codeHash, accountID string) (Room, Role, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Room{}, "", false, fmt.Errorf("begin join transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const inviteQ = `
SELECT room_id, expires_at, revoked_at
FROM cinema_room_invites
WHERE code_hash = $1
FOR UPDATE`

	var (
		roomID    string
		expiresAt time.Time
		revokedAt *time.Time
	)
	err = tx.QueryRow(ctx, inviteQ, codeHash).Scan(&roomID, &expiresAt, &revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Room{}, "", false, errInviteNotFound
	}
	if err != nil {
		return Room{}, "", false, fmt.Errorf("find invite: %w", err)
	}

	// An expired or revoked invite is treated exactly like an unknown one.
	if revokedAt != nil || !expiresAt.After(time.Now()) {
		return Room{}, "", false, errInviteNotFound
	}

	const joinQ = `
INSERT INTO cinema_room_members (room_id, account_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (room_id, account_id) DO NOTHING`
	tag, err := tx.Exec(ctx, joinQ, roomID, accountID, string(RoleMember))
	if err != nil {
		return Room{}, "", false, fmt.Errorf("join room: %w", err)
	}
	created := tag.RowsAffected() > 0

	// Read the caller's resulting role (owner keeps RoleOwner) and the room.
	const roomQ = `
SELECT r.id, r.name, r.owner_id, r.created_at, m.role
FROM cinema_rooms r
JOIN cinema_room_members m ON m.room_id = r.id AND m.account_id = $2
WHERE r.id = $1`

	var (
		room Room
		role string
	)
	if err := tx.QueryRow(ctx, roomQ, roomID, accountID).
		Scan(&room.ID, &room.Name, &room.OwnerID, &room.CreatedAt, &role); err != nil {
		return Room{}, "", false, fmt.Errorf("read joined room: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Room{}, "", false, fmt.Errorf("commit join transaction: %w", err)
	}
	return room, Role(role), created, nil
}

// leaveRoom removes the caller's membership after checking their role. It runs
// in a transaction and locks the membership row FOR UPDATE so that a
// concurrent leave cannot race the role check. The owner is refused with
// errOwnerCannotLeave. A missing membership yields errMemberNotFound, which the
// Service treats as an idempotent success.
func (s *store) leaveRoom(ctx context.Context, roomID, accountID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin leave transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const roleQ = `
SELECT role
FROM cinema_room_members
WHERE room_id = $1 AND account_id = $2
FOR UPDATE`

	var role string
	err = tx.QueryRow(ctx, roleQ, roomID, accountID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return errMemberNotFound
	}
	if err != nil {
		return fmt.Errorf("read membership: %w", err)
	}
	if Role(role) == RoleOwner {
		return errOwnerCannotLeave
	}

	const deleteQ = `
DELETE FROM cinema_room_members
WHERE room_id = $1 AND account_id = $2`
	if _, err := tx.Exec(ctx, deleteQ, roomID, accountID); err != nil {
		return fmt.Errorf("delete membership: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit leave transaction: %w", err)
	}
	return nil
}

// contentSelectedEventType is the outbox event type published when a room's film
// selection changes. It is routed on the room's realtime channel.
const contentSelectedEventType = "content_selected"

// contentSelectedPayload is the event body for a changed selection. It carries
// only what a client needs to render the new state: the room, the selected
// content (or null), the room-state version and when it changed. It carries no
// secrets and never a playback URL or token.
type contentSelectedPayload struct {
	RoomID            string  `json:"roomId"`
	SelectedContentID *string `json:"selectedContentId"`
	SelectionVersion  int64   `json:"selectionVersion"`
	SelectedAt        *string `json:"selectedAt"`
}

// setSelection changes a room's current film selection inside a transaction and
// publishes a content_selected event in the same transaction, so the event can
// never be stored without the change or the change stored without its event.
//
// The room row is locked FOR UPDATE while the selection is written, so
// concurrent changes serialise and the returned version is exact. The caller's
// membership is read in the same transaction and must be the owner or a film
// manager: a non-member yields errMemberNotFound (surfaced as "not found") and a
// member of any other role yields errForbidden. A nil contentID clears the
// selection.
func (s *store) setSelection(ctx context.Context, roomID, accountID string, contentID *string) (Room, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Room{}, fmt.Errorf("begin set selection transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the caller's membership and read their role, so a concurrent leave
	// cannot race the role check.
	const roleQ = `
SELECT role
FROM cinema_room_members
WHERE room_id = $1 AND account_id = $2
FOR UPDATE`
	var role string
	err = tx.QueryRow(ctx, roleQ, roomID, accountID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		// A missing room and non-membership are indistinguishable, so a
		// non-member never learns that the room exists.
		return Room{}, errRoomNotFound
	}
	if err != nil {
		return Room{}, fmt.Errorf("read membership: %w", err)
	}
	if !canSelectFilm(Role(role)) {
		return Room{}, errForbidden
	}

	// Lock the room row and bump the selection version in one statement.
	const updateQ = `
UPDATE cinema_rooms
SET selected_content_id = $2,
    selected_at         = CASE WHEN $2::uuid IS NULL THEN NULL ELSE now() END,
    selection_version   = selection_version + 1
WHERE id = $1
RETURNING ` + roomColumns

	var room Room
	err = tx.QueryRow(ctx, updateQ, roomID, contentID).
		Scan(&room.ID, &room.Name, &room.OwnerID, &room.CreatedAt,
			&room.SelectedContentID, &room.SelectionVersion, &room.SelectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Room{}, errRoomNotFound
	}
	if err != nil {
		return Room{}, fmt.Errorf("update room selection: %w", err)
	}

	if err := publishContentSelected(ctx, tx, room); err != nil {
		return Room{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Room{}, fmt.Errorf("commit set selection transaction: %w", err)
	}
	return room, nil
}

// publishContentSelected appends the content_selected event to the outbox in the
// caller's transaction, on the room's realtime channel.
func publishContentSelected(ctx context.Context, tx pgx.Tx, room Room) error {
	var selectedAt *string
	if room.SelectedAt != nil {
		s := room.SelectedAt.UTC().Format(time.RFC3339Nano)
		selectedAt = &s
	}
	payload, err := json.Marshal(contentSelectedPayload{
		RoomID:            room.ID,
		SelectedContentID: room.SelectedContentID,
		SelectionVersion:  room.SelectionVersion,
		SelectedAt:        selectedAt,
	})
	if err != nil {
		return fmt.Errorf("marshal content_selected event: %w", err)
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{
		Topic:   "room:" + room.ID,
		Type:    contentSelectedEventType,
		Payload: payload,
	}); err != nil {
		return fmt.Errorf("publish content_selected event: %w", err)
	}
	return nil
}

// roleChangedEventType is the outbox event type published when a member's role
// in a room changes (the film manager is assigned or revoked). It is routed on
// the room's realtime channel, so every member sees the new delegation without
// polling.
const roleChangedEventType = "room_role_changed"

// roleChangedPayload is the event body for a role change. It carries the
// affected account and its new role; it carries no secrets.
type roleChangedPayload struct {
	RoomID    string `json:"roomId"`
	AccountID string `json:"accountId"`
	Role      string `json:"role"`
}

// setMemberRole changes a member's role inside a transaction and publishes a
// room_role_changed event in the same transaction. It is used to assign and
// revoke the film manager role.
//
// The caller's membership is locked and read in the same transaction and must be
// the owner: a non-member yields errRoomNotFound (surfaced as "not found") and a
// non-owner member yields errForbidden. The target account must be a member of
// the same room; a missing membership yields errMemberNotFound. At most one film
// manager exists per room: when a member is promoted to film manager any other
// film manager is demoted to a regular member first, so the delegation moves
// rather than accumulates. When the target member is the owner, the change is
// refused with errNotDelegatable.
func (s *store) setMemberRole(ctx context.Context, roomID, actorID, targetID string, role Role) (Member, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Member{}, fmt.Errorf("begin set member role transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the actor's membership and read their role.
	const actorQ = `
SELECT role
FROM cinema_room_members
WHERE room_id = $1 AND account_id = $2
FOR UPDATE`
	var actorRole string
	err = tx.QueryRow(ctx, actorQ, roomID, actorID).Scan(&actorRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return Member{}, errRoomNotFound
	}
	if err != nil {
		return Member{}, fmt.Errorf("read actor membership: %w", err)
	}
	if Role(actorRole) != RoleOwner {
		return Member{}, errForbidden
	}

	// Lock the target's membership. The owner cannot be made a film manager (or
	// a plain member): ownership is separate and cannot be changed here.
	const targetQ = `
SELECT role
FROM cinema_room_members
WHERE room_id = $1 AND account_id = $2
FOR UPDATE`
	var targetRole string
	err = tx.QueryRow(ctx, targetQ, roomID, targetID).Scan(&targetRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return Member{}, errMemberNotFound
	}
	if err != nil {
		return Member{}, fmt.Errorf("read target membership: %w", err)
	}
	if Role(targetRole) == RoleOwner {
		return Member{}, errNotDelegatable
	}

	// At most one film manager per room: demote any current holder before
	// promoting the target, so the delegation moves rather than accumulates.
	if role == RoleFilmManager {
		const demoteQ = `
UPDATE cinema_room_members
SET role = $3
WHERE room_id = $1 AND role = $2 AND account_id <> $4`
		if _, err := tx.Exec(ctx, demoteQ, roomID, string(RoleFilmManager), string(RoleMember), targetID); err != nil {
			return Member{}, fmt.Errorf("demote previous film manager: %w", err)
		}
	}

	const updateQ = `
UPDATE cinema_room_members
SET role = $3
WHERE room_id = $1 AND account_id = $2
RETURNING account_id, role, created_at`
	var member Member
	var roleStr string
	err = tx.QueryRow(ctx, updateQ, roomID, targetID, string(role)).
		Scan(&member.AccountID, &roleStr, &member.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Member{}, errMemberNotFound
	}
	if err != nil {
		return Member{}, fmt.Errorf("update member role: %w", err)
	}
	member.Role = Role(roleStr)

	payload, err := json.Marshal(roleChangedPayload{
		RoomID:    roomID,
		AccountID: member.AccountID,
		Role:      string(member.Role),
	})
	if err != nil {
		return Member{}, fmt.Errorf("marshal room_role_changed event: %w", err)
	}
	if _, err := outbox.Append(ctx, tx, outbox.AppendParams{
		Topic:   "room:" + roomID,
		Type:    roleChangedEventType,
		Payload: payload,
	}); err != nil {
		return Member{}, fmt.Errorf("publish room_role_changed event: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Member{}, fmt.Errorf("commit set member role transaction: %w", err)
	}
	return member, nil
}
