package cinemaroom_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests exercise the database-level owner-integrity constraints directly
// through the pool, bypassing the Service, to prove the guarantees hold even
// when SQL is issued by hand. The deferred constraint triggers fire at COMMIT,
// so rejection can surface either when a statement runs (for example the unique
// index on the owner role) or when the transaction commits.

// runExpectingError runs work inside a transaction and returns the error that
// rejects it. It fails the test if the transaction commits successfully.
func runExpectingError(t *testing.T, ctx context.Context, pool *pgxpool.Pool, work func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := work(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	t.Fatal("transaction committed, but the integrity constraint was expected to reject it")
	return nil
}

// runExpectingSuccess runs work inside a transaction and commits it, failing the
// test on any error.
func runExpectingSuccess(t *testing.T, ctx context.Context, pool *pgxpool.Pool, work func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := work(ctx, tx); err != nil {
		t.Fatalf("statement failed: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
}

// insertRoom inserts a room with an explicit id and owner.
func insertRoom(ctx context.Context, tx pgx.Tx, roomID, name, ownerID string) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO cinema_rooms (id, name, owner_id) VALUES ($1, $2, $3)`,
		roomID, name, ownerID)
	return err
}

// insertMember inserts a membership row.
func insertMember(ctx context.Context, tx pgx.Tx, roomID, accountID, role string) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO cinema_room_members (room_id, account_id, role) VALUES ($1, $2, $3)`,
		roomID, accountID, role)
	return err
}

// countRooms / countMembers read the current row counts.
func countRooms(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM cinema_rooms").Scan(&n); err != nil {
		t.Fatalf("count rooms: %v", err)
	}
	return n
}

func countMembers(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM cinema_room_members").Scan(&n); err != nil {
		t.Fatalf("count members: %v", err)
	}
	return n
}

// TestOwnerIntegrityCreateRoomWithoutOwnerRejected proves a transaction that
// creates a room without a matching owner membership is rejected at commit.
func TestOwnerIntegrityCreateRoomWithoutOwnerRejected(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	other := newAccount(t, env, "other@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000001"

	err := runExpectingError(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "No Owner Room", owner); err != nil {
			return err
		}
		// A regular member, but no owner membership for owner_id.
		return insertMember(ctx, tx, roomID, other, "member")
	})
	if err == nil {
		t.Fatal("expected an error rejecting the ownerless room")
	}

	if got := countRooms(t, ctx, env.db.Pool); got != 0 {
		t.Errorf("rooms = %d after rejection, want 0", got)
	}
	if got := countMembers(t, ctx, env.db.Pool); got != 0 {
		t.Errorf("members = %d after rejection, want 0", got)
	}
}

// TestOwnerIntegritySecondOwnerRejected proves a room cannot gain a second owner
// membership, even without touching owner_id.
func TestOwnerIntegritySecondOwnerRejected(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	second := newAccount(t, env, "second@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000002"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, owner, "owner")
	})

	err := runExpectingError(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return insertMember(ctx, tx, roomID, second, "owner")
	})
	if err == nil {
		t.Fatal("expected an error rejecting the second owner")
	}

	var owners int
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT count(*) FROM cinema_room_members WHERE room_id = $1 AND role = 'owner'", roomID,
	).Scan(&owners); err != nil {
		t.Fatalf("count owners: %v", err)
	}
	if owners != 1 {
		t.Errorf("owner memberships = %d, want 1", owners)
	}
}

// TestOwnerIntegrityDeleteOwnerRejected proves the owner's membership cannot be
// deleted, leaving the room without an owner.
func TestOwnerIntegrityDeleteOwnerRejected(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000003"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, owner, "owner")
	})

	err := runExpectingError(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`DELETE FROM cinema_room_members WHERE room_id = $1 AND account_id = $2`,
			roomID, owner)
		return err
	})
	if err == nil {
		t.Fatal("expected an error rejecting the owner membership deletion")
	}

	var owners int
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT count(*) FROM cinema_room_members WHERE room_id = $1 AND role = 'owner'", roomID,
	).Scan(&owners); err != nil {
		t.Fatalf("count owners: %v", err)
	}
	if owners != 1 {
		t.Errorf("owner memberships = %d after rejection, want 1", owners)
	}
}

// TestOwnerIntegrityDemoteOwnerRejected proves the owner's role cannot be
// changed away from 'owner' without a replacement owner in the same commit.
func TestOwnerIntegrityDemoteOwnerRejected(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000004"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, owner, "owner")
	})

	err := runExpectingError(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE cinema_room_members SET role = 'member' WHERE room_id = $1 AND account_id = $2`,
			roomID, owner)
		return err
	})
	if err == nil {
		t.Fatal("expected an error rejecting the owner demotion")
	}

	var role string
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT role FROM cinema_room_members WHERE room_id = $1 AND account_id = $2", roomID, owner,
	).Scan(&role); err != nil {
		t.Fatalf("read owner role: %v", err)
	}
	if role != "owner" {
		t.Errorf("owner role = %q after rejection, want owner", role)
	}
}

// TestOwnerIntegrityOwnerIDMisreferenceRejected proves owner_id cannot point at
// an account that is not the room's owner member.
func TestOwnerIntegrityOwnerIDMisreferenceRejected(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	other := newAccount(t, env, "other@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000005"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		if err := insertMember(ctx, tx, roomID, owner, "owner"); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, other, "member")
	})

	err := runExpectingError(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE cinema_rooms SET owner_id = $2 WHERE id = $1`, roomID, other)
		return err
	})
	if err == nil {
		t.Fatal("expected an error rejecting owner_id pointing at a non-owner member")
	}

	var ownerID string
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT owner_id FROM cinema_rooms WHERE id = $1", roomID,
	).Scan(&ownerID); err != nil {
		t.Fatalf("read owner_id: %v", err)
	}
	if ownerID != owner {
		t.Errorf("owner_id = %q after rejection, want %q", ownerID, owner)
	}
}

// TestOwnerIntegrityRegularMemberJoinLeaveAllowed proves ordinary members can
// still join and leave freely.
func TestOwnerIntegrityRegularMemberJoinLeaveAllowed(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000006"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, owner, "owner")
	})

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return insertMember(ctx, tx, roomID, member, "member")
	})
	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`DELETE FROM cinema_room_members WHERE room_id = $1 AND account_id = $2`,
			roomID, member)
		return err
	})

	if got := countMembers(t, ctx, env.db.Pool); got != 1 {
		t.Errorf("members = %d after join+leave, want 1 (owner only)", got)
	}
}

// TestOwnerIntegrityDeleteRoomAllowed proves deleting a room (with its owner and
// members) is allowed.
func TestOwnerIntegrityDeleteRoomAllowed(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000007"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, owner, "owner")
	})

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM cinema_rooms WHERE id = $1`, roomID)
		return err
	})

	if got := countRooms(t, ctx, env.db.Pool); got != 0 {
		t.Errorf("rooms = %d after delete, want 0", got)
	}
	if got := countMembers(t, ctx, env.db.Pool); got != 0 {
		t.Errorf("members = %d after cascade, want 0", got)
	}
}

// TestOwnerIntegrityCascadeDeleteOwnerAccount proves deleting an owner's account
// cascades to the room and its members without violating the constraints.
func TestOwnerIntegrityCascadeDeleteOwnerAccount(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")

	const roomID = "aaaaaaaa-0000-0000-0000-000000000008"

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertRoom(ctx, tx, roomID, "Room", owner); err != nil {
			return err
		}
		if err := insertMember(ctx, tx, roomID, owner, "owner"); err != nil {
			return err
		}
		return insertMember(ctx, tx, roomID, member, "member")
	})

	runExpectingSuccess(t, ctx, env.db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, owner)
		return err
	})

	if got := countRooms(t, ctx, env.db.Pool); got != 0 {
		t.Errorf("rooms = %d after cascade, want 0", got)
	}
	if got := countMembers(t, ctx, env.db.Pool); got != 0 {
		t.Errorf("members = %d after cascade, want 0", got)
	}
}
