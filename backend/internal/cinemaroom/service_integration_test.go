package cinemaroom_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the cinemaroom service, the identity service (used only to
// create accounts, since cinemaroom references account ids) and the isolated
// database.
type testEnv struct {
	rooms *cinemaroom.Service
	db    testdb.Database
}

// newTestEnv creates an isolated schema, applies the real embedded migrations
// and returns a configured cinemaroom service.
func newTestEnv(t *testing.T) testEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	return testEnv{
		rooms: cinemaroom.NewService(db.Pool, cinemaroom.Config{}, discardLogger()),
		db:    db,
	}
}

// newAccount registers an account through the identity module and returns its
// id, so cinemaroom memberships reference real accounts (the foreign keys
// require it).
func newAccount(t *testing.T, env testEnv, email string) string {
	t.Helper()
	svc := identity.NewService(env.db.Pool, identity.Config{}, discardLogger())
	auth, err := svc.Register(context.Background(), email, "secret-password")
	if err != nil {
		t.Fatalf("register account %s: %v", email, err)
	}
	return auth.Account.ID
}

func TestCreateRoomAddsOwnerAsMember(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "  Cozy Cinema  ")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if room.ID == "" {
		t.Fatal("room id is empty")
	}
	if room.Name != "Cozy Cinema" {
		t.Errorf("room name = %q, want %q", room.Name, "Cozy Cinema")
	}
	if room.OwnerID != owner {
		t.Errorf("room owner = %q, want %q", room.OwnerID, owner)
	}
	if room.CreatedAt.IsZero() {
		t.Error("room createdAt is zero")
	}

	// The owner must be listed as a member with the owner role.
	details, err := env.rooms.GetRoom(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("GetRoom: %v", err)
	}
	if len(details.Members) != 1 {
		t.Fatalf("members = %d, want 1", len(details.Members))
	}
	if details.Members[0].AccountID != owner || details.Members[0].Role != cinemaroom.RoleOwner {
		t.Errorf("owner membership = %+v, want account %s role owner", details.Members[0], owner)
	}
}

func TestCreateRoomRejectsInvalidName(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	for _, name := range []string{"", "   "} {
		if _, err := env.rooms.CreateRoom(ctx, owner, name); err != cinemaroom.ErrInvalidName {
			t.Errorf("CreateRoom(%q) error = %v, want ErrInvalidName", name, err)
		}
	}
}

func TestCreateRoomIsAtomic(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// An unknown account id violates the owner_id foreign key. Both the room
	// row and the owner membership must be rolled back.
	_, err := env.rooms.CreateRoom(ctx, "00000000-0000-0000-0000-000000000000", "Broken Room")
	if err == nil {
		t.Fatal("CreateRoom with a non-existent owner succeeded, want error")
	}

	var rooms int
	if err := env.db.Pool.QueryRow(ctx, "SELECT count(*) FROM cinema_rooms").Scan(&rooms); err != nil {
		t.Fatalf("count rooms: %v", err)
	}
	if rooms != 0 {
		t.Errorf("cinema_rooms has %d rows after a failed create, want 0", rooms)
	}
	var members int
	if err := env.db.Pool.QueryRow(ctx, "SELECT count(*) FROM cinema_room_members").Scan(&members); err != nil {
		t.Fatalf("count members: %v", err)
	}
	if members != 0 {
		t.Errorf("cinema_room_members has %d rows after a failed create, want 0", members)
	}
}

func TestListRoomsReturnsOnlyMemberships(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	alice := newAccount(t, env, "alice@example.com")
	bob := newAccount(t, env, "bob@example.com")

	aliceRoom, err := env.rooms.CreateRoom(ctx, alice, "Alice Room")
	if err != nil {
		t.Fatalf("CreateRoom alice: %v", err)
	}
	if _, err := env.rooms.CreateRoom(ctx, bob, "Bob Room"); err != nil {
		t.Fatalf("CreateRoom bob: %v", err)
	}

	rooms, err := env.rooms.ListRooms(ctx, alice)
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if len(rooms) != 1 {
		t.Fatalf("alice rooms = %d, want 1", len(rooms))
	}
	if rooms[0].ID != aliceRoom.ID || rooms[0].Role != cinemaroom.RoleOwner {
		t.Errorf("alice room = %+v, want room %s role owner", rooms[0], aliceRoom.ID)
	}
}

func TestListRoomsEmpty(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	lonely := newAccount(t, env, "lonely@example.com")

	rooms, err := env.rooms.ListRooms(ctx, lonely)
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if rooms == nil {
		t.Fatal("ListRooms returned nil, want an empty non-nil slice")
	}
	if len(rooms) != 0 {
		t.Errorf("rooms = %d, want 0", len(rooms))
	}
}

func TestGetRoomByMember(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Shared Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	invite, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if _, _, err := env.rooms.JoinByInvite(ctx, member, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}

	details, err := env.rooms.GetRoom(ctx, member, room.ID)
	if err != nil {
		t.Fatalf("GetRoom as member: %v", err)
	}
	if details.ID != room.ID {
		t.Errorf("room id = %q, want %q", details.ID, room.ID)
	}
	if len(details.Members) != 2 {
		t.Fatalf("members = %d, want 2", len(details.Members))
	}
}

func TestGetRoomRejectsOutsider(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	outsider := newAccount(t, env, "outsider@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Private Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// An existing room the caller is not part of, and a room that does not
	// exist, must be indistinguishable: both are ErrNotFound.
	if _, err := env.rooms.GetRoom(ctx, outsider, room.ID); err != cinemaroom.ErrNotFound {
		t.Errorf("GetRoom as outsider error = %v, want ErrNotFound", err)
	}
	if _, err := env.rooms.GetRoom(ctx, outsider, "00000000-0000-0000-0000-000000000000"); err != cinemaroom.ErrNotFound {
		t.Errorf("GetRoom unknown room error = %v, want ErrNotFound", err)
	}
}

func TestCreateInviteByOwner(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	created, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if created.Code == "" {
		t.Fatal("invite code is empty")
	}
	if created.RoomID != room.ID {
		t.Errorf("invite room = %q, want %q", created.RoomID, room.ID)
	}
	if !created.ExpiresAt.After(time.Now()) {
		t.Error("invite already expired")
	}

	// Only the hash must be stored, never the raw code.
	var storedHash string
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT code_hash FROM cinema_room_invites WHERE id = $1", created.ID,
	).Scan(&storedHash); err != nil {
		t.Fatalf("read code_hash: %v", err)
	}
	if storedHash == created.Code {
		t.Fatal("raw invite code is stored in the database")
	}
}

func TestCreateInviteForbiddenForMember(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	invite, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite owner: %v", err)
	}
	if _, _, err := env.rooms.JoinByInvite(ctx, member, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}

	if _, err := env.rooms.CreateInvite(ctx, member, room.ID); err != cinemaroom.ErrForbidden {
		t.Errorf("CreateInvite as member error = %v, want ErrForbidden", err)
	}
}

func TestJoinByInviteSucceeds(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	joiner := newAccount(t, env, "joiner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	joined, created, err := env.rooms.JoinByInvite(ctx, joiner, invite.Code)
	if err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}
	if !created {
		t.Error("created = false, want true for a new membership")
	}
	if joined.ID != room.ID {
		t.Errorf("joined room = %q, want %q", joined.ID, room.ID)
	}

	rooms, err := env.rooms.ListRooms(ctx, joiner)
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if len(rooms) != 1 || rooms[0].Role != cinemaroom.RoleMember {
		t.Errorf("joiner rooms = %+v, want one room with role member", rooms)
	}
}

func TestJoinByInviteRejectsWrongCode(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	joiner := newAccount(t, env, "joiner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	if _, err := env.rooms.CreateInvite(ctx, owner, room.ID); err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	if _, _, err := env.rooms.JoinByInvite(ctx, joiner, "totally-made-up-code"); err != cinemaroom.ErrInvalidInvite {
		t.Errorf("JoinByInvite with wrong code error = %v, want ErrInvalidInvite", err)
	}
}

func TestJoinByInviteRejectsExpiredInvite(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	joiner := newAccount(t, env, "joiner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	// Force the invite into the past directly in the database.
	if _, err := env.db.Pool.Exec(ctx,
		"UPDATE cinema_room_invites SET expires_at = now() - interval '1 hour' WHERE id = $1", invite.ID,
	); err != nil {
		t.Fatalf("expire invite: %v", err)
	}

	if _, _, err := env.rooms.JoinByInvite(ctx, joiner, invite.Code); err != cinemaroom.ErrInvalidInvite {
		t.Errorf("JoinByInvite expired error = %v, want ErrInvalidInvite", err)
	}
}

func TestJoinByInviteRejectsRevokedInvite(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	joiner := newAccount(t, env, "joiner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if _, err := env.db.Pool.Exec(ctx,
		"UPDATE cinema_room_invites SET revoked_at = now() WHERE id = $1", invite.ID,
	); err != nil {
		t.Fatalf("revoke invite: %v", err)
	}

	if _, _, err := env.rooms.JoinByInvite(ctx, joiner, invite.Code); err != cinemaroom.ErrInvalidInvite {
		t.Errorf("JoinByInvite revoked error = %v, want ErrInvalidInvite", err)
	}
}

func TestJoinByInviteTwiceIsIdempotent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	joiner := newAccount(t, env, "joiner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, _ := env.rooms.CreateInvite(ctx, owner, room.ID)

	if _, created, err := env.rooms.JoinByInvite(ctx, joiner, invite.Code); err != nil || !created {
		t.Fatalf("first JoinByInvite: created=%v err=%v", created, err)
	}
	if _, created, err := env.rooms.JoinByInvite(ctx, joiner, invite.Code); err != nil || created {
		t.Fatalf("second JoinByInvite: created=%v err=%v, want created=false no error", created, err)
	}

	var members int
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT count(*) FROM cinema_room_members WHERE room_id = $1 AND account_id = $2", room.ID, joiner,
	).Scan(&members); err != nil {
		t.Fatalf("count memberships: %v", err)
	}
	if members != 1 {
		t.Errorf("memberships = %d, want 1 (no duplicate)", members)
	}
}

func TestJoinByInviteConcurrently(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	joiner := newAccount(t, env, "joiner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, _ := env.rooms.CreateInvite(ctx, owner, room.ID)

	const attempts = 8
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		createdBy int
	)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created, err := env.rooms.JoinByInvite(ctx, joiner, invite.Code)
			if err != nil {
				t.Errorf("concurrent JoinByInvite: %v", err)
				return
			}
			if created {
				mu.Lock()
				createdBy++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if createdBy != 1 {
		t.Errorf("memberships created = %d, want exactly 1", createdBy)
	}

	var members int
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT count(*) FROM cinema_room_members WHERE room_id = $1 AND account_id = $2", room.ID, joiner,
	).Scan(&members); err != nil {
		t.Fatalf("count memberships: %v", err)
	}
	if members != 1 {
		t.Errorf("memberships = %d, want 1 after concurrent joins", members)
	}
}

func TestLeaveRoomAsMember(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, _ := env.rooms.CreateInvite(ctx, owner, room.ID)
	if _, _, err := env.rooms.JoinByInvite(ctx, member, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}

	if err := env.rooms.LeaveRoom(ctx, member, room.ID); err != nil {
		t.Fatalf("LeaveRoom: %v", err)
	}

	if _, err := env.rooms.GetRoom(ctx, member, room.ID); err != cinemaroom.ErrNotFound {
		t.Errorf("GetRoom after leave error = %v, want ErrNotFound", err)
	}
}

func TestLeaveRoomRejectsOwner(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")

	if err := env.rooms.LeaveRoom(ctx, owner, room.ID); err != cinemaroom.ErrOwnerCannotLeave {
		t.Errorf("LeaveRoom as owner error = %v, want ErrOwnerCannotLeave", err)
	}

	// The owner must still be a member.
	details, err := env.rooms.GetRoom(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("GetRoom after failed leave: %v", err)
	}
	if len(details.Members) != 1 {
		t.Errorf("members = %d, want 1", len(details.Members))
	}
}

func TestLeaveRoomIsIdempotent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	invite, _ := env.rooms.CreateInvite(ctx, owner, room.ID)
	if _, _, err := env.rooms.JoinByInvite(ctx, member, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}

	if err := env.rooms.LeaveRoom(ctx, member, room.ID); err != nil {
		t.Fatalf("first LeaveRoom: %v", err)
	}
	if err := env.rooms.LeaveRoom(ctx, member, room.ID); err != nil {
		t.Fatalf("second LeaveRoom: %v, want idempotent success", err)
	}
}

func TestInviteCodeIsStoredOnlyAsHash(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")

	room, _ := env.rooms.CreateRoom(ctx, owner, "Room")
	created, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx,
		"SELECT count(*) FROM cinema_room_invites WHERE code_hash = $1", created.Code,
	).Scan(&count); err != nil {
		t.Fatalf("query by raw code: %v", err)
	}
	if count != 0 {
		t.Fatal("raw invite code is findable in the database")
	}
}
