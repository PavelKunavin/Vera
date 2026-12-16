package viewing_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testEnv bundles the viewing service and the collaborating services the tests
// set data up with, over one isolated migrated schema.
type testEnv struct {
	viewing   *viewing.Service
	identity  *identity.Service
	rooms     *cinemaroom.Service
	catalog   *catalog.Service
	licensing *licensing.Service
	billing   *billing.Service
	db        testdb.Database
}

// newTestEnv creates an isolated schema, applies the real embedded migrations
// and returns a configured viewing service wired to the real collaborating
// modules.
func newTestEnv(t *testing.T) testEnv {
	t.Helper()
	return newTestEnvConfig(t, viewing.Config{})
}

// newTestEnvConfig is newTestEnv with an explicit viewing configuration, so a
// test can inject a controlled clock for playback.
func newTestEnvConfig(t *testing.T, cfg viewing.Config) testEnv {
	return newTestEnvDefer(t, cfg, false)
}

// newTestEnvDefer is newTestEnvConfig with an explicit licensing-deferral
// setting, so a test can exercise the permissive prototype mode (a session
// created without a licence) while the default stays enforced.
func newTestEnvDefer(t *testing.T, cfg viewing.Config, deferLicensing bool) testEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	identitySvc := identity.NewService(db.Pool, identity.Config{}, discardLogger())
	roomsSvc := cinemaroom.NewService(db.Pool, cinemaroom.Config{}, discardLogger())
	catalogSvc := catalog.NewService(db.Pool, catalog.Config{}, discardLogger())
	licensingSvc := licensing.NewService(db.Pool, discardLogger())
	billingSvc := billing.NewService(db.Pool, billing.Config{}, discardLogger())

	cfg.DeferLicensingChecks = deferLicensing
	viewingSvc := viewing.NewService(db.Pool, roomsSvc, catalogSvc, licensingSvc, billingSvc,
		cfg, discardLogger())

	return testEnv{
		viewing:   viewingSvc,
		identity:  identitySvc,
		rooms:     roomsSvc,
		catalog:   catalogSvc,
		licensing: licensingSvc,
		billing:   billingSvc,
		db:        db,
	}
}

// newAccount registers an account through the identity module and returns its id.
func newAccount(t *testing.T, env testEnv, email string) string {
	t.Helper()
	auth, err := env.identity.Register(context.Background(), email, "secret-password")
	if err != nil {
		t.Fatalf("register account %s: %v", email, err)
	}
	return auth.Account.ID
}

// newRoom creates a room owned by owner and returns its id.
func newRoom(t *testing.T, env testEnv, owner, name string) string {
	t.Helper()
	room, err := env.rooms.CreateRoom(context.Background(), owner, name)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	return room.ID
}

// joinRoom adds member to a room through a real invite.
func joinRoom(t *testing.T, env testEnv, owner, member, roomID string) {
	t.Helper()
	ctx := context.Background()
	invite, err := env.rooms.CreateInvite(ctx, owner, roomID)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if _, _, err := env.rooms.JoinByInvite(ctx, member, invite.Code); err != nil {
		t.Fatalf("JoinByInvite: %v", err)
	}
}

// defaultMovieDurationMS is the running length used for movie content created
// by tests, so a movie session (whose content must have a known duration since
// 000013) can be created. It is a plain two hours.
const defaultMovieDurationMS int64 = 2 * 60 * 60 * 1000

// newContent inserts a catalog entry and returns its id. A movie is created with
// a known duration, because viewing only admits content whose playable duration
// is known; pass an explicit NULL with newContentNoDuration to exercise the
// unknown-duration path.
func newContent(t *testing.T, env testEnv, contentType, title string) string {
	t.Helper()
	var duration *int64
	if contentType == "movie" {
		d := defaultMovieDurationMS
		duration = &d
	}
	return insertContent(t, env, contentType, title, duration)
}

// newContentNoDuration inserts a movie with no known duration, for the tests
// that must show such content is not admitted to viewing.
func newContentNoDuration(t *testing.T, env testEnv, title string) string {
	t.Helper()
	return insertContent(t, env, "movie", title, nil)
}

// insertContent inserts a catalog entry with an optional duration (milliseconds,
// movies only) and returns its id.
func insertContent(t *testing.T, env testEnv, contentType, title string, durationMS *int64) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status, duration_ms)
		 VALUES ($1, $2, 'available', $3) RETURNING id`,
		contentType, title, durationMS,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert content %q: %v", title, err)
	}
	return id
}

// newSeason inserts a season under a series content entry.
func newSeason(t *testing.T, env testEnv, contentID string, number int) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_seasons (content_id, season_number, title)
		 VALUES ($1, $2, $3) RETURNING id`,
		contentID, number, "Season",
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert season: %v", err)
	}
	return id
}

// newEpisode inserts an episode under a season.
func newEpisode(t *testing.T, env testEnv, seasonID string, number int) string {
	t.Helper()
	var id string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_episodes (season_id, episode_number, title, duration_seconds)
		 VALUES ($1, $2, $3, 3000) RETURNING id`,
		seasonID, number, "Episode",
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert episode: %v", err)
	}
	return id
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }
func timePtr(v time.Time) *time.Time {
	return &v
}

// termsParams builds complete terms valid at at.
func termsParams(at time.Time, maxViewers int) licensing.TermsParams {
	return licensing.TermsParams{
		AllowsGroupViewing:        boolPtr(true),
		MaxViewers:                intPtr(maxViewers),
		MaxSessionDurationSeconds: intPtr(7200),
		ValidFrom:                 timePtr(at.Add(-24 * time.Hour)),
		Territories:               []string{"US", "CA"},
	}
}

// activeLicense creates an active license for content with complete terms.
func activeLicense(t *testing.T, env testEnv, contentID string, maxViewers int) {
	t.Helper()
	ctx := context.Background()
	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "Studio", ContractRef: "CTR-1",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, termsParams(time.Now().UTC(), maxViewers))
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus active: %v", err)
	}
}

// createSession creates a session as organizer and fails the test on error.
func createSession(t *testing.T, env testEnv, organizer, roomID, contentID string) viewing.SessionDetails {
	t.Helper()
	details, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID:    roomID,
		ContentID: contentID,
		Territory: "US",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return details
}

// --- 1. Session creation with a valid license ------------------------------------

func TestCreateSessionWithValidLicense(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	if details.ID == "" {
		t.Fatal("session id is empty")
	}
	if details.RoomID != roomID || details.ContentID != contentID {
		t.Errorf("room/content = %q/%q, want %q/%q", details.RoomID, details.ContentID, roomID, contentID)
	}
	if details.OrganizerID != organizer {
		t.Errorf("organizer = %q, want %q", details.OrganizerID, organizer)
	}
	if details.Status != viewing.StatusPendingPayment {
		t.Errorf("status = %q, want pending_payment", details.Status)
	}
	if details.License == nil || details.License.MaxViewers != 4 || !details.License.AllowsGroupViewing {
		t.Errorf("license snapshot = %+v, want 4 viewers, group allowed", details.License)
	}
	if details.License == nil || len(details.License.Territories) != 2 {
		t.Errorf("territories = %v, want two", details.License)
	}
	// The organiser is a participant from the start.
	if len(details.Participants) != 1 {
		t.Fatalf("participants = %d, want 1", len(details.Participants))
	}
	if details.Participants[0].Role != viewing.RoleOrganizer || details.Participants[0].State != viewing.ParticipationActive {
		t.Errorf("organizer participant = %+v, want active organizer", details.Participants[0])
	}
}

// --- 2. Denied when no license exists --------------------------------------------

func TestCreateSessionNoLicenseDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")

	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrLicenseUnavailable) {
		t.Fatalf("error = %v, want ErrLicenseUnavailable", err)
	}

	var sessions int
	if err := env.db.Pool.QueryRow(context.Background(), "SELECT count(*) FROM viewing_sessions").Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 0 {
		t.Errorf("viewing_sessions has %d rows after a denied create, want 0", sessions)
	}
}

// --- 3. Denied for the wrong territory -------------------------------------------

func TestCreateSessionWrongTerritoryDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "JP",
	})
	if !errors.Is(err, viewing.ErrLicenseUnavailable) {
		t.Fatalf("error = %v, want ErrLicenseUnavailable", err)
	}
}

// --- 4. Denied when group viewing is not permitted -------------------------------

func TestCreateSessionGroupViewingDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")

	ctx := context.Background()
	lic, err := env.licensing.CreateLicense(ctx, licensing.LicenseParams{
		ContentID: contentID, Licensor: "Studio", ContractRef: "CTR-1",
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}
	terms := licensing.TermsParams{
		AllowsGroupViewing:        boolPtr(false),
		MaxViewers:                intPtr(4),
		MaxSessionDurationSeconds: intPtr(7200),
		ValidFrom:                 timePtr(time.Now().Add(-time.Hour)),
		Territories:               []string{"US"},
	}
	tv, err := env.licensing.CreateTermsVersion(ctx, lic.ID, terms)
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}
	if _, err := env.licensing.SetStatus(ctx, lic.ID, licensing.StatusActive); err != nil {
		t.Fatalf("SetStatus active: %v", err)
	}

	_, err = env.viewing.CreateSession(ctx, organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrLicenseUnavailable) {
		t.Fatalf("error = %v, want ErrLicenseUnavailable", err)
	}
}

// --- 5. Denied when the expected viewer count exceeds the license ----------------

func TestCreateSessionViewerLimitExceededDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 2)

	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "US", ExpectedViewers: 3,
	})
	if !errors.Is(err, viewing.ErrLicenseUnavailable) {
		t.Fatalf("error = %v, want ErrLicenseUnavailable", err)
	}
}

// --- 6. The license snapshot is preserved across licence changes -----------------

func TestSessionLicenseSnapshotIsPreserved(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 2)

	details := createSession(t, env, organizer, roomID, contentID)
	if details.License == nil || details.License.MaxViewers != 2 {
		t.Fatalf("snapshot max viewers = %+v, want 2", details.License)
	}

	// Add a new, larger terms version and activate it. The existing session must
	// keep its captured snapshot.
	licID := details.License.LicenseID
	tv, err := env.licensing.CreateTermsVersion(ctx, licID, termsParams(time.Now().UTC(), 10))
	if err != nil {
		t.Fatalf("CreateTermsVersion: %v", err)
	}
	if _, err := env.licensing.ActivateTermsVersion(ctx, tv.ID); err != nil {
		t.Fatalf("ActivateTermsVersion: %v", err)
	}

	reloaded, err := env.viewing.GetSession(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if reloaded.License == nil || reloaded.License.MaxViewers != 2 {
		t.Errorf("snapshot max viewers after license change = %+v, want 2", reloaded.License)
	}
	if reloaded.License == nil || reloaded.License.TermsVersionID != details.License.TermsVersionID {
		t.Errorf("snapshot terms version changed: %q -> %q",
			details.License.TermsVersionID, reloaded.License.TermsVersionID)
	}
}

// --- 7. A session references a valid room and content ----------------------------

func TestCreateSessionUnknownContentDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")

	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: "11111111-1111-1111-1111-111111111111", Territory: "US",
	})
	if !errors.Is(err, viewing.ErrContentUnavailable) {
		t.Fatalf("error = %v, want ErrContentUnavailable", err)
	}
}

func TestCreateSessionHiddenContentDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")

	var contentID string
	err := env.db.Pool.QueryRow(context.Background(),
		`INSERT INTO catalog_contents (content_type, title, status)
		 VALUES ('movie', 'Hidden', 'hidden') RETURNING id`).Scan(&contentID)
	if err != nil {
		t.Fatalf("insert hidden content: %v", err)
	}
	activeLicense(t, env, contentID, 4)

	_, err = env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrContentUnavailable) {
		t.Fatalf("error = %v, want ErrContentUnavailable", err)
	}
}

// --- 8. Episode selection is unambiguous -----------------------------------------

func TestCreateSessionEpisodeMustBelongToSeries(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")

	seriesA := newContent(t, env, "series", "Series A")
	seasonA := newSeason(t, env, seriesA, 1)
	episodeA := newEpisode(t, env, seasonA, 1)
	activeLicense(t, env, seriesA, 4)

	otherSeries := newContent(t, env, "series", "Series B")
	activeLicense(t, env, otherSeries, 4)

	// An episode that belongs to a different series is rejected.
	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: otherSeries, EpisodeID: episodeA, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrInvalidInput) {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}

	// The matching series/episode pair succeeds.
	details, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: seriesA, EpisodeID: episodeA, Territory: "US",
	})
	if err != nil {
		t.Fatalf("CreateSession matching episode: %v", err)
	}
	if details.EpisodeID == nil || *details.EpisodeID != episodeA {
		t.Errorf("episode id = %v, want %q", details.EpisodeID, episodeA)
	}

	// An episode on a movie is rejected.
	movie := newContent(t, env, "movie", "Movie")
	activeLicense(t, env, movie, 4)
	_, err = env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: movie, EpisodeID: episodeA, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrInvalidInput) {
		t.Fatalf("movie with episode error = %v, want ErrInvalidInput", err)
	}
}

// --- 9. Joining a session --------------------------------------------------------

func TestJoinSession(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	viewer := newAccount(t, env, "viewer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	joinRoom(t, env, organizer, viewer, roomID)
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	participant, created, err := env.viewing.Join(context.Background(), viewer, details.ID)
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if !created {
		t.Error("first join reported not created")
	}
	if participant.AccountID != viewer || participant.Role != viewing.RoleViewer {
		t.Errorf("participant = %+v, want active viewer %q", participant, viewer)
	}
}

// --- 10. Denied for a non-room-member --------------------------------------------

func TestJoinNonMemberDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	outsider := newAccount(t, env, "outsider@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	_, _, err := env.viewing.Join(context.Background(), outsider, details.ID)
	if !errors.Is(err, viewing.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

// --- 11. Repeated join is idempotent ---------------------------------------------

func TestJoinIsIdempotent(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	viewer := newAccount(t, env, "viewer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	joinRoom(t, env, organizer, viewer, roomID)
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	first, created, err := env.viewing.Join(context.Background(), viewer, details.ID)
	if err != nil || !created {
		t.Fatalf("first Join: participant=%+v created=%v err=%v", first, created, err)
	}
	second, created, err := env.viewing.Join(context.Background(), viewer, details.ID)
	if err != nil {
		t.Fatalf("second Join: %v", err)
	}
	if created {
		t.Error("second join reported created, want replay")
	}
	if second.ID != first.ID {
		t.Errorf("second join id = %q, want %q", second.ID, first.ID)
	}

	var active int
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM viewing_participants WHERE session_id = $1 AND account_id = $2 AND state = 'active'`,
		details.ID, viewer).Scan(&active); err != nil {
		t.Fatalf("count participants: %v", err)
	}
	if active != 1 {
		t.Errorf("active participation rows = %d, want 1", active)
	}
}

// --- 12. Leaving a session -------------------------------------------------------

func TestLeaveSession(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	viewer := newAccount(t, env, "viewer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	joinRoom(t, env, organizer, viewer, roomID)
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)
	if _, _, err := env.viewing.Join(context.Background(), viewer, details.ID); err != nil {
		t.Fatalf("Join: %v", err)
	}

	if err := env.viewing.Leave(context.Background(), viewer, details.ID); err != nil {
		t.Fatalf("Leave: %v", err)
	}

	var state string
	var leftAt *time.Time
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT state, left_at FROM viewing_participants WHERE session_id = $1 AND account_id = $2`,
		details.ID, viewer).Scan(&state, &leftAt); err != nil {
		t.Fatalf("read participant: %v", err)
	}
	if state != "left" || leftAt == nil {
		t.Errorf("participant after leave = state %q left_at %v, want left/<set>", state, leftAt)
	}

	// Leaving again is idempotent.
	if err := env.viewing.Leave(context.Background(), viewer, details.ID); err != nil {
		t.Fatalf("repeated Leave: %v", err)
	}
}

// --- 13. The organizer cannot leave ----------------------------------------------

func TestOrganizerCannotLeave(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	err := env.viewing.Leave(context.Background(), organizer, details.ID)
	if !errors.Is(err, viewing.ErrOrganizerCannotLeave) {
		t.Fatalf("error = %v, want ErrOrganizerCannotLeave", err)
	}
}

// --- 14. Concurrent joins respect the license viewer limit -----------------------

func TestConcurrentJoinRespectsLimit(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	// Limit three: the organiser plus at most two more.
	activeLicense(t, env, contentID, 3)

	details := createSession(t, env, organizer, roomID, contentID)

	const joiners = 5
	accounts := make([]string, joiners)
	for i := 0; i < joiners; i++ {
		accounts[i] = newAccount(t, env, "viewer"+string(rune('a'+i))+"@example.com")
		joinRoom(t, env, organizer, accounts[i], roomID)
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		okCount int
	)
	for _, acct := range accounts {
		wg.Add(1)
		go func(accountID string) {
			defer wg.Done()
			_, created, err := env.viewing.Join(context.Background(), accountID, details.ID)
			if err == nil && created {
				mu.Lock()
				okCount++
				mu.Unlock()
			}
		}(acct)
	}
	wg.Wait()

	var active int
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM viewing_participants WHERE session_id = $1 AND state = 'active'`,
		details.ID).Scan(&active); err != nil {
		t.Fatalf("count active: %v", err)
	}
	if active > 3 {
		t.Errorf("active participants = %d, want at most 3", active)
	}
	if active != 3 {
		t.Errorf("active participants = %d, want exactly 3 (the limit)", active)
	}
}

// --- 15. Linking a payment checks its ownership ----------------------------------

func TestLinkPayment(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	res, err := env.billing.CreatePayment(context.Background(), billing.CreatePaymentParams{
		PayerID:          organizer,
		ViewingSessionID: details.ID,
		AmountMinor:      599,
		Currency:         "USD",
		IdempotencyKey:   "pay-1",
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}

	session, err := env.viewing.LinkPayment(context.Background(), organizer, details.ID, res.Payment.ID)
	if err != nil {
		t.Fatalf("LinkPayment: %v", err)
	}
	if session.PaymentID == nil || *session.PaymentID != res.Payment.ID {
		t.Errorf("payment id = %v, want %q", session.PaymentID, res.Payment.ID)
	}

	// Linking the same payment again is idempotent.
	if _, err := env.viewing.LinkPayment(context.Background(), organizer, details.ID, res.Payment.ID); err != nil {
		t.Fatalf("repeated LinkPayment: %v", err)
	}
}

func TestLinkPaymentWrongSessionRejected(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	// A payment bound to a different session must be rejected.
	res, err := env.billing.CreatePayment(context.Background(), billing.CreatePaymentParams{
		PayerID:          organizer,
		ViewingSessionID: "33333333-3333-3333-3333-333333333333",
		AmountMinor:      599,
		Currency:         "USD",
		IdempotencyKey:   "pay-other",
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}

	_, err = env.viewing.LinkPayment(context.Background(), organizer, details.ID, res.Payment.ID)
	if !errors.Is(err, viewing.ErrPaymentMismatch) {
		t.Fatalf("error = %v, want ErrPaymentMismatch", err)
	}
}

func TestLinkPaymentWrongPayerRejected(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	other := newAccount(t, env, "other@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	res, err := env.billing.CreatePayment(context.Background(), billing.CreatePaymentParams{
		PayerID:          other,
		ViewingSessionID: details.ID,
		AmountMinor:      599,
		Currency:         "USD",
		IdempotencyKey:   "pay-otherpayer",
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}

	_, err = env.viewing.LinkPayment(context.Background(), organizer, details.ID, res.Payment.ID)
	if !errors.Is(err, viewing.ErrPaymentMismatch) {
		t.Fatalf("error = %v, want ErrPaymentMismatch", err)
	}
}

// --- 16. A session cannot become ready without a paid payment --------------------

func TestConfirmPaymentWithoutLinkFails(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	_, err := env.viewing.ConfirmPayment(context.Background(), organizer, details.ID)
	if !errors.Is(err, viewing.ErrPaymentNotLinked) {
		t.Fatalf("error = %v, want ErrPaymentNotLinked", err)
	}
}

func TestConfirmPaymentUnpaidFails(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	res, err := env.billing.CreatePayment(context.Background(), billing.CreatePaymentParams{
		PayerID:          organizer,
		ViewingSessionID: details.ID,
		AmountMinor:      599,
		Currency:         "USD",
		IdempotencyKey:   "pay-unpaid",
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if _, err := env.viewing.LinkPayment(context.Background(), organizer, details.ID, res.Payment.ID); err != nil {
		t.Fatalf("LinkPayment: %v", err)
	}

	_, err = env.viewing.ConfirmPayment(context.Background(), organizer, details.ID)
	if !errors.Is(err, viewing.ErrPaymentNotPaid) {
		t.Fatalf("error = %v, want ErrPaymentNotPaid", err)
	}
}

// --- 17. A session becomes ready after a confirmed payment -----------------------

func TestConfirmPaymentSuccess(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	ctx := context.Background()
	res, err := env.billing.CreatePayment(ctx, billing.CreatePaymentParams{
		PayerID:          organizer,
		ViewingSessionID: details.ID,
		AmountMinor:      599,
		Currency:         "USD",
		IdempotencyKey:   "pay-ok",
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: res.Payment.ID, IdempotencyKey: "pay-ok-success",
	}); err != nil {
		t.Fatalf("SimulateSuccess: %v", err)
	}
	if _, err := env.viewing.LinkPayment(ctx, organizer, details.ID, res.Payment.ID); err != nil {
		t.Fatalf("LinkPayment: %v", err)
	}

	session, err := env.viewing.ConfirmPayment(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("ConfirmPayment: %v", err)
	}
	if session.Status != viewing.StatusReady {
		t.Errorf("status = %q, want ready", session.Status)
	}

	// A repeated confirmation is idempotent.
	again, err := env.viewing.ConfirmPayment(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("repeated ConfirmPayment: %v", err)
	}
	if again.Status != viewing.StatusReady {
		t.Errorf("repeated status = %q, want ready", again.Status)
	}
}

// --- 18. Legal lifecycle transitions ---------------------------------------------

func TestLifecycleStartEnd(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)
	advanceToReady(t, env, organizer, details.ID)

	ctx := context.Background()
	started, err := env.viewing.Start(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started.Status != viewing.StatusActive || started.StartedAt == nil {
		t.Errorf("started = %+v, want active with started_at", started)
	}

	ended, err := env.viewing.End(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if ended.Status != viewing.StatusEnded || ended.EndedAt == nil {
		t.Errorf("ended = %+v, want ended with ended_at", ended)
	}

	// Ending again is idempotent.
	again, err := env.viewing.End(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("repeated End: %v", err)
	}
	if again.Status != viewing.StatusEnded {
		t.Errorf("repeated End status = %q, want ended", again.Status)
	}
}

// --- 19. Illegal transitions are refused -----------------------------------------

func TestIllegalTransitions(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)
	ctx := context.Background()

	// A pending session cannot be started (its payment is not confirmed).
	pending := createSession(t, env, organizer, roomID, contentID)
	if _, err := env.viewing.Start(ctx, organizer, pending.ID); !errors.Is(err, viewing.ErrInvalidTransition) {
		t.Errorf("Start pending error = %v, want ErrInvalidTransition", err)
	}

	// A pending session cannot be ended.
	if _, err := env.viewing.End(ctx, organizer, pending.ID); !errors.Is(err, viewing.ErrInvalidTransition) {
		t.Errorf("End pending error = %v, want ErrInvalidTransition", err)
	}

	// A cancelled session cannot be started.
	cancelled := createSession(t, env, organizer, roomID, contentID)
	if _, err := env.viewing.Cancel(ctx, organizer, cancelled.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if _, err := env.viewing.Start(ctx, organizer, cancelled.ID); !errors.Is(err, viewing.ErrInvalidTransition) {
		t.Errorf("Start cancelled error = %v, want ErrInvalidTransition", err)
	}
	// Cancelling again is idempotent.
	if _, err := env.viewing.Cancel(ctx, organizer, cancelled.ID); err != nil {
		t.Errorf("repeated Cancel: %v", err)
	}
}

// --- 20. Access rights -----------------------------------------------------------

func TestAccessRights(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	member := newAccount(t, env, "member@example.com")
	outsider := newAccount(t, env, "outsider@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	joinRoom(t, env, organizer, member, roomID)
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)
	ctx := context.Background()

	details := createSession(t, env, organizer, roomID, contentID)

	// A room member may read the session.
	if _, err := env.viewing.GetSession(ctx, member, details.ID); err != nil {
		t.Errorf("member GetSession: %v", err)
	}
	// An outsider may not — and must not learn it exists.
	if _, err := env.viewing.GetSession(ctx, outsider, details.ID); !errors.Is(err, viewing.ErrNotFound) {
		t.Errorf("outsider GetSession error = %v, want ErrNotFound", err)
	}
	// A member who is not the organiser may not manage the session.
	if _, err := env.viewing.Cancel(ctx, member, details.ID); !errors.Is(err, viewing.ErrForbidden) {
		t.Errorf("member Cancel error = %v, want ErrForbidden", err)
	}
	// An outsider may not cancel it either.
	if _, err := env.viewing.Cancel(ctx, outsider, details.ID); !errors.Is(err, viewing.ErrNotFound) {
		t.Errorf("outsider Cancel error = %v, want ErrNotFound", err)
	}
}

// --- 21. Listing a room's sessions -----------------------------------------------

func TestListRoomSessions(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	outsider := newAccount(t, env, "outsider@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)
	ctx := context.Background()

	createSession(t, env, organizer, roomID, contentID)
	createSession(t, env, organizer, roomID, contentID)

	sessions, page, err := env.viewing.ListRoomSessions(ctx, organizer, roomID, viewing.ListFilter{})
	if err != nil {
		t.Fatalf("ListRoomSessions: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(sessions))
	}
	if page.Limit != viewing.DefaultPageSize {
		t.Errorf("page limit = %d, want %d", page.Limit, viewing.DefaultPageSize)
	}

	// A non-member cannot list the room's sessions.
	if _, _, err := env.viewing.ListRoomSessions(ctx, outsider, roomID, viewing.ListFilter{}); !errors.Is(err, viewing.ErrNotFound) {
		t.Errorf("outsider ListRoomSessions error = %v, want ErrNotFound", err)
	}
}

// --- 22. The session must reference an existing room -----------------------------

func TestCreateSessionUnknownRoomDenied(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: "11111111-1111-1111-1111-111111111111", ContentID: contentID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrRoomAccessDenied) {
		t.Fatalf("error = %v, want ErrRoomAccessDenied", err)
	}
}

// --- 23. A session's immutable fields cannot be changed in the database ----------

func TestSessionImmutableFieldsGuarded(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	_, err := env.db.Pool.Exec(context.Background(),
		`UPDATE viewing_sessions SET max_viewers = 999 WHERE id = $1`, details.ID)
	if err == nil {
		t.Fatal("updating an immutable session field succeeded, want a guard error")
	}
}

// --- 24. An illegal status change is refused in the database ---------------------

func TestSessionStatusGuard(t *testing.T) {
	env := newTestEnv(t)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film")
	activeLicense(t, env, contentID, 4)

	details := createSession(t, env, organizer, roomID, contentID)

	// pending_payment -> active is not a legal transition.
	_, err := env.db.Pool.Exec(context.Background(),
		`UPDATE viewing_sessions SET status = 'active' WHERE id = $1`, details.ID)
	if err == nil {
		t.Fatal("illegal status transition succeeded, want a guard error")
	}

	var status string
	if err := env.db.Pool.QueryRow(context.Background(),
		`SELECT status FROM viewing_sessions WHERE id = $1`, details.ID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "pending_payment" {
		t.Errorf("status = %q, want pending_payment", status)
	}
}

// --- 25. All migrations apply in order -------------------------------------------

func TestAllMigrationsApply(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	rows, err := env.db.Pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	defer rows.Close()

	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate versions: %v", err)
	}
	// The expected count is derived from the embedded migrations, so adding a
	// migration never leaves this assertion stale. Verifying it is non-zero also
	// proves the embed actually carries the files.
	want := migrations.Count()
	if want == 0 {
		t.Fatal("no embedded migrations found")
	}
	if len(versions) != want {
		t.Fatalf("applied migrations = %d (%v), want %d", len(versions), versions, want)
	}
	for i, v := range versions {
		if v != int64(i+1) {
			t.Errorf("version[%d] = %d, want %d", i, v, i+1)
		}
	}
}

// advanceToReady links a successfully-paid payment and confirms it, moving a
// freshly created session to ready.
func advanceToReady(t *testing.T, env testEnv, organizer, sessionID string) {
	t.Helper()
	ctx := context.Background()
	res, err := env.billing.CreatePayment(ctx, billing.CreatePaymentParams{
		PayerID:          organizer,
		ViewingSessionID: sessionID,
		AmountMinor:      599,
		Currency:         "USD",
		IdempotencyKey:   "adv-" + sessionID,
	})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if _, err := env.billing.SimulateSuccess(ctx, billing.SimulateSuccessParams{
		PaymentID: res.Payment.ID, IdempotencyKey: "adv-ok-" + sessionID,
	}); err != nil {
		t.Fatalf("SimulateSuccess: %v", err)
	}
	if _, err := env.viewing.LinkPayment(ctx, organizer, sessionID, res.Payment.ID); err != nil {
		t.Fatalf("LinkPayment: %v", err)
	}
	if _, err := env.viewing.ConfirmPayment(ctx, organizer, sessionID); err != nil {
		t.Fatalf("ConfirmPayment: %v", err)
	}
}

// --- Prototype mode: a session with no licence snapshot ----------------------------

// TestCreateSessionWithoutLicenceInPrototypeMode proves that, in the permissive
// prototype mode, a session can be created for published content that has no
// licence at all, and that it captures no snapshot (License is nil) rather than
// a fabricated one. The whole flow still reaches active, so the video can be
// delivered.
func TestCreateSessionWithoutLicenceInPrototypeMode(t *testing.T) {
	ctx := context.Background()
	env := newTestEnvDefer(t, viewing.Config{}, true)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film") // published, no licence

	details, err := env.viewing.CreateSession(ctx, organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "US", ExpectedViewers: 1,
	})
	if err != nil {
		t.Fatalf("CreateSession in prototype mode: %v", err)
	}
	if details.License != nil {
		t.Fatalf("license snapshot = %+v, want nil (no licence captured)", details.License)
	}

	// The session must still reach active through the demo-payment path.
	advanceToReady(t, env, organizer, details.ID)
	active, err := env.viewing.Start(ctx, organizer, details.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if active.Status != viewing.StatusActive {
		t.Fatalf("status = %q, want active", active.Status)
	}
	// The storage really holds NULLs, not a zero-valued snapshot.
	var licenseID *string
	var maxViewers *int
	if err := env.db.Pool.QueryRow(ctx,
		`SELECT license_id, max_viewers FROM viewing_sessions WHERE id = $1`, details.ID,
	).Scan(&licenseID, &maxViewers); err != nil {
		t.Fatalf("read snapshot columns: %v", err)
	}
	if licenseID != nil || maxViewers != nil {
		t.Errorf("snapshot columns = %v/%v, want NULL/NULL", licenseID, maxViewers)
	}
}

// TestCreateSessionLicenceStillEnforcedByDefault proves the permissive mode is
// opt-in: with the default (production) configuration a session for unpublished-
// licence content is still refused.
func TestCreateSessionLicenceStillEnforcedByDefault(t *testing.T) {
	env := newTestEnvDefer(t, viewing.Config{}, false)
	organizer := newAccount(t, env, "organizer@example.com")
	roomID := newRoom(t, env, organizer, "Room")
	contentID := newContent(t, env, "movie", "Film") // published, no licence

	_, err := env.viewing.CreateSession(context.Background(), organizer, viewing.CreateSessionParams{
		RoomID: roomID, ContentID: contentID, Territory: "US",
	})
	if !errors.Is(err, viewing.ErrLicenseUnavailable) {
		t.Fatalf("error = %v, want ErrLicenseUnavailable", err)
	}
}
