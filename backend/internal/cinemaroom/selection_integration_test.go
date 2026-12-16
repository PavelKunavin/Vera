package cinemaroom_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
)

// fakeCatalog is a minimal catalog stand-in for the room-selection rules: it
// answers only "does this published content exist". Only published content is
// returned, exactly like the real read API, so a hidden or unknown id is
// indistinguishable from the caller's point of view.
type fakeCatalog struct {
	available map[string]struct{}
}

func (f fakeCatalog) GetContent(_ context.Context, id string) (catalog.Content, error) {
	if _, ok := f.available[id]; ok {
		return catalog.Content{ID: id, Type: catalog.ContentTypeMovie, Status: catalog.StatusAvailable}, nil
	}
	return catalog.Content{}, catalog.ErrNotFound
}

// fakeLicensing is a minimal licensing stand-in: it returns a fixed decision for
// a set of allowed content ids. It does not evaluate real terms — that is the
// licensing module's own, separately tested concern.
type fakeLicensing struct {
	allowed map[string]bool
	err     error
}

func (f fakeLicensing) CheckAvailabilityAnyTerritory(_ context.Context, req licensing.CheckRequest) (licensing.Decision, error) {
	if f.err != nil {
		return licensing.Decision{}, f.err
	}
	if f.allowed[req.ContentID] {
		return licensing.Decision{Allowed: true, Outcome: licensing.OutcomeAllowed}, nil
	}
	return licensing.Decision{Allowed: false, Outcome: licensing.OutcomeNoLicense}, nil
}

// fakeSessions is a minimal session-activity stand-in.
type fakeSessions struct {
	active bool
	err    error
}

func (f fakeSessions) HasActiveSession(_ context.Context, _ string) (bool, error) {
	return f.active, f.err
}

// withSelection builds a room service whose selection collaborators are the
// given fakes, on top of the standard test env. Licensing is enforced (the
// production behaviour).
func withSelection(t *testing.T, env testEnv, cat cinemaroom.Catalog, lic cinemaroom.Licensing, sessions cinemaroom.SessionActivity) *cinemaroom.Service {
	t.Helper()
	return withSelectionConfig(t, env, cinemaroom.Config{}, cat, lic, sessions)
}

// withSelectionConfig is withSelection with an explicit cinemaroom
// configuration, so a test can exercise the permissive prototype mode
// (DeferLicensingChecks) without touching the other collaborators.
func withSelectionConfig(t *testing.T, env testEnv, cfg cinemaroom.Config, cat cinemaroom.Catalog, lic cinemaroom.Licensing, sessions cinemaroom.SessionActivity) *cinemaroom.Service {
	t.Helper()
	svc := cinemaroom.NewService(env.db.Pool, cfg, discardLogger())
	svc.SetSelectionCollaborators(cat, lic)
	svc.SetSessionActivity(sessions)
	return svc
}

func TestSetSelectionStoresAndBumpsVersion(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{},
	)

	updated, err := svc.SetSelection(ctx, owner, room.ID, &contentID)
	if err != nil {
		t.Fatalf("SetSelection: %v", err)
	}
	if updated.SelectedContentID == nil || *updated.SelectedContentID != contentID {
		t.Errorf("selectedContentId = %v, want %s", updated.SelectedContentID, contentID)
	}
	if updated.SelectedAt == nil {
		t.Error("selectedAt is nil, want a timestamp")
	}
	if updated.SelectionVersion != 1 {
		t.Errorf("selectionVersion = %d, want 1", updated.SelectionVersion)
	}

	// A second change bumps the version again.
	other := "22222222-2222-2222-2222-222222222222"
	svc2 := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{other: {}}},
		fakeLicensing{allowed: map[string]bool{other: true}},
		fakeSessions{},
	)
	updated2, err := svc2.SetSelection(ctx, owner, room.ID, &other)
	if err != nil {
		t.Fatalf("SetSelection second: %v", err)
	}
	if updated2.SelectionVersion != 2 {
		t.Errorf("selectionVersion = %d, want 2", updated2.SelectionVersion)
	}
}

func TestSetSelectionClear(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{},
	)
	if _, err := svc.SetSelection(ctx, owner, room.ID, &contentID); err != nil {
		t.Fatalf("SetSelection: %v", err)
	}

	cleared, err := svc.SetSelection(ctx, owner, room.ID, nil)
	if err != nil {
		t.Fatalf("SetSelection clear: %v", err)
	}
	if cleared.SelectedContentID != nil {
		t.Errorf("selectedContentId = %v, want nil after clear", cleared.SelectedContentID)
	}
	if cleared.SelectedAt != nil {
		t.Errorf("selectedAt = %v, want nil after clear", cleared.SelectedAt)
	}
	if cleared.SelectionVersion != 2 {
		t.Errorf("selectionVersion = %d, want 2 (clearing still bumps)", cleared.SelectionVersion)
	}
}

func TestSetSelectionRejectsUnknownContent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	svc := withSelection(t, env, fakeCatalog{}, fakeLicensing{}, fakeSessions{})
	unknown := "99999999-9999-9999-9999-999999999999"
	if _, err := svc.SetSelection(ctx, owner, room.ID, &unknown); !errors.Is(err, cinemaroom.ErrContentUnavailable) {
		t.Errorf("err = %v, want ErrContentUnavailable", err)
	}
}

func TestSetSelectionRejectsUnlicensedContent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	// Content exists and is published, but the licence check denies it.
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{}},
		fakeSessions{},
	)
	if _, err := svc.SetSelection(ctx, owner, room.ID, &contentID); !errors.Is(err, cinemaroom.ErrLicenseUnavailable) {
		t.Errorf("err = %v, want ErrLicenseUnavailable", err)
	}
}

func TestSetSelectionRejectedWhileSessionActive(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{active: true},
	)
	if _, err := svc.SetSelection(ctx, owner, room.ID, &contentID); !errors.Is(err, cinemaroom.ErrSessionActive) {
		t.Errorf("err = %v, want ErrSessionActive", err)
	}

	// Clearing is also refused while a session runs, so the running session and
	// the selection stay consistent.
	if _, err := svc.SetSelection(ctx, owner, room.ID, nil); !errors.Is(err, cinemaroom.ErrSessionActive) {
		t.Errorf("clear while active err = %v, want ErrSessionActive", err)
	}
}

func TestSetSelectionRequiresOwner(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")
	outsider := newAccount(t, env, "outsider@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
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

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{},
	)

	// A plain member cannot change the selection.
	if _, err := svc.SetSelection(ctx, member, room.ID, &contentID); !errors.Is(err, cinemaroom.ErrForbidden) {
		t.Errorf("member err = %v, want ErrForbidden", err)
	}
	// A non-member sees "not found", indistinguishable from a missing room.
	if _, err := svc.SetSelection(ctx, outsider, room.ID, &contentID); !errors.Is(err, cinemaroom.ErrNotFound) {
		t.Errorf("outsider err = %v, want ErrNotFound", err)
	}
}

func TestSetSelectionPublishesContentSelectedEvent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{},
	)
	if _, err := svc.SetSelection(ctx, owner, room.ID, &contentID); err != nil {
		t.Fatalf("SetSelection: %v", err)
	}

	var (
		topic   string
		typ     string
		payload []byte
	)
	err = env.db.Pool.QueryRow(ctx,
		`SELECT topic, type, payload FROM outbox_events WHERE type = 'content_selected' ORDER BY seq DESC LIMIT 1`,
	).Scan(&topic, &typ, &payload)
	if err != nil {
		t.Fatalf("read content_selected event: %v", err)
	}
	if topic != "room:"+room.ID {
		t.Errorf("topic = %q, want room:%s", topic, room.ID)
	}

	var body struct {
		RoomID            string  `json:"roomId"`
		SelectedContentID *string `json:"selectedContentId"`
		SelectionVersion  int64   `json:"selectionVersion"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode payload: %v (payload: %s)", err, payload)
	}
	if body.RoomID != room.ID {
		t.Errorf("payload roomId = %q, want %q", body.RoomID, room.ID)
	}
	if body.SelectedContentID == nil || *body.SelectedContentID != contentID {
		t.Errorf("payload selectedContentId = %v, want %s", body.SelectedContentID, contentID)
	}
	if body.SelectionVersion != 1 {
		t.Errorf("payload selectionVersion = %d, want 1", body.SelectionVersion)
	}
}

func TestSetSelectionNoEventOnRefusedChange(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// No content available: the selection is refused and nothing is published.
	svc := withSelection(t, env, fakeCatalog{}, fakeLicensing{}, fakeSessions{})
	unknown := "99999999-9999-9999-9999-999999999999"
	if _, err := svc.SetSelection(ctx, owner, room.ID, &unknown); err == nil {
		t.Fatal("SetSelection with unknown content succeeded, want error")
	}

	var count int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM outbox_events WHERE type = 'content_selected'`).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 0 {
		t.Errorf("content_selected events = %d, want 0 after a refused change", count)
	}
}

func TestSelectionPersistsAcrossReads(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{},
	)
	if _, err := svc.SetSelection(ctx, owner, room.ID, &contentID); err != nil {
		t.Fatalf("SetSelection: %v", err)
	}

	// The selection is visible to any member through GetRoom (the reconnect
	// path: a client re-reads the room's current state).
	details, err := env.rooms.GetRoom(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("GetRoom: %v", err)
	}
	if details.SelectedContentID == nil || *details.SelectedContentID != contentID {
		t.Errorf("GetRoom selectedContentId = %v, want %s", details.SelectedContentID, contentID)
	}

	// And through the room list.
	summaries, err := env.rooms.ListRooms(ctx, owner)
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("rooms = %d, want 1", len(summaries))
	}
	if summaries[0].SelectedContentID == nil || *summaries[0].SelectedContentID != contentID {
		t.Errorf("list selectedContentId = %v, want %s", summaries[0].SelectedContentID, contentID)
	}
}

// --- Prototype mode: selection without a licence ----------------------------------

func TestSetSelectionAllowedWithoutLicenceInPrototypeMode(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	// The content exists and is published, but no licence allows it. With the
	// permissive prototype mode on, the selection must succeed.
	svc := withSelectionConfig(t, env,
		cinemaroom.Config{DeferLicensingChecks: true},
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{}},
		fakeSessions{},
	)
	updated, err := svc.SetSelection(ctx, owner, room.ID, &contentID)
	if err != nil {
		t.Fatalf("SetSelection in prototype mode: %v", err)
	}
	if updated.SelectedContentID == nil || *updated.SelectedContentID != contentID {
		t.Errorf("selectedContentId = %v, want %s", updated.SelectedContentID, contentID)
	}
}

func TestSetSelectionStillRejectsHiddenContentInPrototypeMode(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// Even in the permissive mode the publication check survives: a hidden or
	// unknown film stays unselectable.
	svc := withSelectionConfig(t, env,
		cinemaroom.Config{DeferLicensingChecks: true},
		fakeCatalog{},
		fakeLicensing{allowed: map[string]bool{}},
		fakeSessions{},
	)
	hidden := "99999999-9999-9999-9999-999999999999"
	if _, err := svc.SetSelection(ctx, owner, room.ID, &hidden); !errors.Is(err, cinemaroom.ErrContentUnavailable) {
		t.Errorf("err = %v, want ErrContentUnavailable", err)
	}
}

// --- Film manager: assignment, revocation and the selection right ------------------

func TestFilmManagerCanSelectAndOthersCannot(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	manager := newAccount(t, env, "manager@example.com")
	plain := newAccount(t, env, "plain@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	addMember := func(accountID string) {
		invite, ierr := env.rooms.CreateInvite(ctx, owner, room.ID)
		if ierr != nil {
			t.Fatalf("CreateInvite: %v", ierr)
		}
		if _, _, jerr := env.rooms.JoinByInvite(ctx, accountID, invite.Code); jerr != nil {
			t.Fatalf("JoinByInvite: %v", jerr)
		}
	}
	addMember(manager)
	addMember(plain)

	// The owner assigns the film manager role.
	member, err := env.rooms.SetFilmManager(ctx, owner, room.ID, manager)
	if err != nil {
		t.Fatalf("SetFilmManager: %v", err)
	}
	if member.Role != cinemaroom.RoleFilmManager {
		t.Errorf("role = %q, want film_manager", member.Role)
	}

	contentID := "11111111-1111-1111-1111-111111111111"
	svc := withSelection(t, env,
		fakeCatalog{available: map[string]struct{}{contentID: {}}},
		fakeLicensing{allowed: map[string]bool{contentID: true}},
		fakeSessions{},
	)

	// The film manager may change the selection.
	if _, err := svc.SetSelection(ctx, manager, room.ID, &contentID); err != nil {
		t.Fatalf("film manager SetSelection: %v", err)
	}
	// A plain member still may not.
	if _, err := svc.SetSelection(ctx, plain, room.ID, &contentID); !errors.Is(err, cinemaroom.ErrForbidden) {
		t.Errorf("plain member err = %v, want ErrForbidden", err)
	}
	// After revocation the former manager is a plain member again.
	if _, err := env.rooms.RevokeFilmManager(ctx, owner, room.ID, manager); err != nil {
		t.Fatalf("RevokeFilmManager: %v", err)
	}
	if _, err := svc.SetSelection(ctx, manager, room.ID, &contentID); !errors.Is(err, cinemaroom.ErrForbidden) {
		t.Errorf("revoked manager err = %v, want ErrForbidden", err)
	}
}

func TestFilmManagerDelegationMovesRatherThanAccumulates(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	first := newAccount(t, env, "first@example.com")
	second := newAccount(t, env, "second@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	for _, accountID := range []string{first, second} {
		invite, ierr := env.rooms.CreateInvite(ctx, owner, room.ID)
		if ierr != nil {
			t.Fatalf("CreateInvite: %v", ierr)
		}
		if _, _, jerr := env.rooms.JoinByInvite(ctx, accountID, invite.Code); jerr != nil {
			t.Fatalf("JoinByInvite: %v", jerr)
		}
	}

	if _, err := env.rooms.SetFilmManager(ctx, owner, room.ID, first); err != nil {
		t.Fatalf("SetFilmManager first: %v", err)
	}
	if _, err := env.rooms.SetFilmManager(ctx, owner, room.ID, second); err != nil {
		t.Fatalf("SetFilmManager second: %v", err)
	}

	// Exactly one film manager remains (the latest), and the previous holder is
	// a regular member.
	var managers int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM cinema_room_members WHERE room_id = $1 AND role = 'film_manager'`,
		room.ID).Scan(&managers); err != nil {
		t.Fatalf("count film managers: %v", err)
	}
	if managers != 1 {
		t.Errorf("film managers = %d, want 1", managers)
	}
	var firstRole string
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT role FROM cinema_room_members WHERE room_id = $1 AND account_id = $2`,
		room.ID, first).Scan(&firstRole); err != nil {
		t.Fatalf("read first role: %v", err)
	}
	if firstRole != string(cinemaroom.RoleMember) {
		t.Errorf("previous film manager role = %q, want member", firstRole)
	}
}

func TestFilmManagerAssignmentRules(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	member := newAccount(t, env, "member@example.com")
	outsider := newAccount(t, env, "outsider@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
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

	// Only the owner may assign: a member is refused.
	if _, err := env.rooms.SetFilmManager(ctx, member, room.ID, member); !errors.Is(err, cinemaroom.ErrForbidden) {
		t.Errorf("member assign err = %v, want ErrForbidden", err)
	}
	// A non-member sees not found.
	if _, err := env.rooms.SetFilmManager(ctx, outsider, room.ID, member); !errors.Is(err, cinemaroom.ErrNotFound) {
		t.Errorf("outsider assign err = %v, want ErrNotFound", err)
	}
	// The target must be a member.
	if _, err := env.rooms.SetFilmManager(ctx, owner, room.ID, outsider); !errors.Is(err, cinemaroom.ErrMemberNotFound) {
		t.Errorf("non-member target err = %v, want ErrMemberNotFound", err)
	}
	// The owner cannot be made the film manager.
	if _, err := env.rooms.SetFilmManager(ctx, owner, room.ID, owner); !errors.Is(err, cinemaroom.ErrNotDelegatable) {
		t.Errorf("owner target err = %v, want ErrNotDelegatable", err)
	}
}

func TestFilmManagerCannotManageInvites(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	owner := newAccount(t, env, "owner@example.com")
	manager := newAccount(t, env, "manager@example.com")

	room, err := env.rooms.CreateRoom(ctx, owner, "Room")
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	invite, err := env.rooms.CreateInvite(ctx, owner, room.ID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if _, _, err := env.rooms.JoinByInvite(ctx, manager, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}
	if _, err := env.rooms.SetFilmManager(ctx, owner, room.ID, manager); err != nil {
		t.Fatalf("SetFilmManager: %v", err)
	}

	// A film manager has only the selection right; creating invites stays
	// owner-only.
	if _, err := env.rooms.CreateInvite(ctx, manager, room.ID); !errors.Is(err, cinemaroom.ErrForbidden) {
		t.Errorf("film manager CreateInvite err = %v, want ErrForbidden", err)
	}
}
