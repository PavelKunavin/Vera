// Package config loads the Vera backend configuration from environment
// variables and validates it before the application starts.
//
// Configuration is immutable after loading and is passed explicitly to the
// components that need it. No global state is used.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the complete runtime configuration of the backend.
type Config struct {
	// Env identifies the runtime environment, for example "development" or
	// "production". It controls logging format and may influence defaults.
	Env string

	HTTPAddr            string
	HTTPReadTimeout     time.Duration
	HTTPWriteTimeout    time.Duration
	HTTPIdleTimeout     time.Duration
	HTTPShutdownTimeout time.Duration
	HTTPReadyTimeout    time.Duration

	DB         Database
	Identity   Identity
	CinemaRoom CinemaRoom
	Catalog    Catalog
	Viewing    Viewing
	Chat       Chat
	Realtime   Realtime
	Media      Media
	Billing    Billing
	Licensing  Licensing
}

// Licensing holds content-licence enforcement settings.
type Licensing struct {
	// DeferChecks disables the mandatory content-licence availability checks
	// that gate choosing a room's film and creating a viewing session, and
	// allows a session to be created without capturing a licence snapshot (the
	// snapshot columns are then NULL, meaning "no licence", never a fabricated
	// licence). It exists so the early prototype can run end to end with test
	// content that has no real ContentLicense at all.
	//
	// It is a development/test aid and must be false in production. The gate is
	// not merely a default: Load refuses to start a production server with it
	// enabled, even if it was forced on through the environment, so a
	// misconfiguration fails loudly at startup instead of quietly turning off
	// licence enforcement in production.
	DeferChecks bool
}

// Identity holds settings for the identity module (registration, login and
// sessions).
type Identity struct {
	SessionTTL           time.Duration
	SessionTouchInterval time.Duration
	MaxConcurrentHashes  int

	// BootstrapAdminEmails are the accounts to promote to the admin role at
	// startup. They are a trusted, out-of-band way to create administrators
	// (never a public request): an email must already belong to a registered
	// account, and promoting an unknown email does nothing. This keeps
	// privileged roles out of the public registration path.
	BootstrapAdminEmails []string
}

// CinemaRoom holds settings for the cinemaroom module.
type CinemaRoom struct {
	// InviteTTL is how long a newly created cinema room invite remains valid.
	InviteTTL time.Duration
}

// Catalog holds settings for the catalog module.
type Catalog struct {
	// DefaultPageSize is the page size used when a catalog request omits the
	// limit parameter.
	DefaultPageSize int

	// MaxPageSize is the largest page size a single catalog request may ask
	// for.
	MaxPageSize int
}

// Viewing holds settings for the viewing module.
type Viewing struct {
	// DefaultPageSize is the page size used when a viewing session listing
	// omits the limit parameter.
	DefaultPageSize int

	// MaxPageSize is the largest page size a single viewing session listing may
	// ask for.
	MaxPageSize int
}

// Media holds settings for the media module.
type Media struct {
	// StorageRoot is the application-owned directory the blobstore writes
	// media files to. It must be a real, configured path (never a shared temp
	// directory). It is created if it does not exist. The default is a
	// "media" subdirectory of the process working directory, which is suitable
	// for local development.
	StorageRoot string

	// MaxUploadBytes is the largest single asset the server accepts, so a
	// misconfigured or malicious upload cannot fill the disk. The default is
	// generous for a poster and a modest film.
	MaxUploadBytes int64
}

// Billing holds settings for the billing module.
type Billing struct {
	// SimulatorEnabled controls whether the payment simulator's outcome
	// endpoints (simulate success/failure/cancel/refund) are exposed. It is a
	// development/test aid and must be false in production: with it false the
	// endpoints answer 404 (they do not exist), so a deployed environment can
	// never let a client mark a payment as paid. It defaults to true only when
	// the environment is development or test.
	//
	// The gate is not merely a default: Load refuses to start a production
	// server with the simulator enabled, even if it was forced on through the
	// environment. A misconfiguration therefore fails loudly at startup instead
	// of quietly exposing a way to mark payments as paid.
	SimulatorEnabled bool
}

// Chat holds settings for the chat module.
type Chat struct {
	// DefaultPageSize is the page size used when a chat history request omits
	// the limit parameter.
	DefaultPageSize int

	// MaxPageSize is the largest page size a single chat history request may
	// ask for.
	MaxPageSize int
}

// Realtime holds settings for the realtime WebSocket transport.
type Realtime struct {
	// WriteQueueSize is the number of outbound frames buffered per connection.
	// A client that cannot keep up is disconnected rather than allowed to block
	// others.
	WriteQueueSize int

	// MaxInboundBytes bounds the size of a single inbound frame.
	MaxInboundBytes int

	// PingInterval is how often the server pings an idle connection.
	PingInterval time.Duration

	// ControlRatePerSecond and ControlBurst bound the control frames one
	// connection may send, using a token bucket.
	ControlRatePerSecond int

	// ControlBurst is the token-bucket capacity for control frames.
	ControlBurst int

	// ReconcileInterval is how often the delivery loop re-reads the outbox even
	// without a notification.
	ReconcileInterval time.Duration

	// MaxSubscriptionsPerConnection bounds how many channels one connection may
	// subscribe to.
	MaxSubscriptionsPerConnection int
}

// Database holds PostgreSQL connection pool settings.
type Database struct {
	Host           string
	Port           int
	User           string
	Password       string
	Name           string
	SSLMode        string
	MaxConns       int32
	MinConns       int32
	ConnectTimeout time.Duration
}

// SafeSummary returns a human readable description of the database settings
// that never contains the password. It is intended for logs.
func (d Database) SafeSummary() string {
	return fmt.Sprintf(
		"host=%s port=%d user=%s dbname=%s sslmode=%s max_conns=%d min_conns=%d",
		d.Host, d.Port, d.User, d.Name, d.SSLMode, d.MaxConns, d.MinConns,
	)
}

// Load reads the configuration from environment variables, applies defaults
// suitable for local development and validates the result. All problems are
// collected and returned together so they can be fixed in one pass.
func Load() (Config, error) {
	l := &loader{}

	env := l.withDefault("VERA_ENV", "development")
	cfg := Config{
		Env:                 env,
		HTTPAddr:            l.withDefault("VERA_HTTP_ADDR", ":8080"),
		HTTPReadTimeout:     l.duration("VERA_HTTP_READ_TIMEOUT", 10*time.Second),
		HTTPWriteTimeout:    l.duration("VERA_HTTP_WRITE_TIMEOUT", 15*time.Second),
		HTTPIdleTimeout:     l.duration("VERA_HTTP_IDLE_TIMEOUT", 60*time.Second),
		HTTPShutdownTimeout: l.duration("VERA_HTTP_SHUTDOWN_TIMEOUT", 10*time.Second),
		HTTPReadyTimeout:    l.duration("VERA_HTTP_READY_TIMEOUT", 2*time.Second),
		DB: Database{
			Host:           l.withDefault("VERA_DB_HOST", "127.0.0.1"),
			Port:           l.integer("VERA_DB_PORT", 5432),
			User:           l.required("VERA_DB_USER"),
			Password:       l.optional("VERA_DB_PASSWORD"),
			Name:           l.required("VERA_DB_NAME"),
			SSLMode:        l.withDefault("VERA_DB_SSLMODE", "disable"),
			MaxConns:       l.int32("VERA_DB_MAX_CONNS", 10),
			MinConns:       l.int32("VERA_DB_MIN_CONNS", 1),
			ConnectTimeout: l.duration("VERA_DB_CONNECT_TIMEOUT", 5*time.Second),
		},
		Identity: Identity{
			SessionTTL:           l.duration("VERA_IDENTITY_SESSION_TTL", 30*24*time.Hour),
			SessionTouchInterval: l.duration("VERA_IDENTITY_SESSION_TOUCH_INTERVAL", 5*time.Minute),
			MaxConcurrentHashes:  l.integer("VERA_IDENTITY_MAX_CONCURRENT_HASHES", 2),
			BootstrapAdminEmails: l.commaSeparated("VERA_IDENTITY_BOOTSTRAP_ADMIN_EMAILS"),
		},
		CinemaRoom: CinemaRoom{
			InviteTTL: l.duration("VERA_CINEMAROOM_INVITE_TTL", 7*24*time.Hour),
		},
		Catalog: Catalog{
			DefaultPageSize: l.integer("VERA_CATALOG_DEFAULT_PAGE_SIZE", 20),
			MaxPageSize:     l.integer("VERA_CATALOG_MAX_PAGE_SIZE", 100),
		},
		Viewing: Viewing{
			DefaultPageSize: l.integer("VERA_VIEWING_DEFAULT_PAGE_SIZE", 20),
			MaxPageSize:     l.integer("VERA_VIEWING_MAX_PAGE_SIZE", 100),
		},
		Chat: Chat{
			DefaultPageSize: l.integer("VERA_CHAT_DEFAULT_PAGE_SIZE", 50),
			MaxPageSize:     l.integer("VERA_CHAT_MAX_PAGE_SIZE", 100),
		},
		Realtime: Realtime{
			WriteQueueSize:                l.integer("VERA_REALTIME_WRITE_QUEUE_SIZE", 64),
			MaxInboundBytes:               l.integer("VERA_REALTIME_MAX_INBOUND_BYTES", 4096),
			PingInterval:                  l.duration("VERA_REALTIME_PING_INTERVAL", 30*time.Second),
			ControlRatePerSecond:          l.integer("VERA_REALTIME_CONTROL_RATE_PER_SECOND", 5),
			ControlBurst:                  l.integer("VERA_REALTIME_CONTROL_BURST", 10),
			ReconcileInterval:             l.duration("VERA_REALTIME_RECONCILE_INTERVAL", 5*time.Second),
			MaxSubscriptionsPerConnection: l.integer("VERA_REALTIME_MAX_SUBSCRIPTIONS", 100),
		},
		Media: Media{
			StorageRoot:    l.withDefault("VERA_MEDIA_STORAGE_ROOT", "media"),
			MaxUploadBytes: l.int64("VERA_MEDIA_MAX_UPLOAD_BYTES", 2*1024*1024*1024),
		},
		Billing: Billing{
			SimulatorEnabled: l.boolDefault("VERA_BILLING_SIMULATOR_ENABLED", simulatorDefault(env)),
		},
		Licensing: Licensing{
			DeferChecks: l.boolDefault("VERA_LICENSING_DEFER_CHECKS", licensingDeferDefault(env)),
		},
	}

	errs := append(l.errs, cfg.validate()...)
	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return cfg, nil
}

func (c Config) validate() []string {
	var errs []string

	if strings.TrimSpace(c.Env) == "" {
		errs = append(errs, "VERA_ENV must not be empty")
	}
	if strings.TrimSpace(c.HTTPAddr) == "" {
		errs = append(errs, "VERA_HTTP_ADDR must not be empty")
	}
	if c.HTTPReadTimeout <= 0 {
		errs = append(errs, "VERA_HTTP_READ_TIMEOUT must be positive")
	}
	if c.HTTPWriteTimeout <= 0 {
		errs = append(errs, "VERA_HTTP_WRITE_TIMEOUT must be positive")
	}
	if c.HTTPIdleTimeout <= 0 {
		errs = append(errs, "VERA_HTTP_IDLE_TIMEOUT must be positive")
	}
	if c.HTTPShutdownTimeout <= 0 {
		errs = append(errs, "VERA_HTTP_SHUTDOWN_TIMEOUT must be positive")
	}
	if c.HTTPReadyTimeout <= 0 {
		errs = append(errs, "VERA_HTTP_READY_TIMEOUT must be positive")
	}

	if strings.TrimSpace(c.DB.Host) == "" {
		errs = append(errs, "VERA_DB_HOST must not be empty")
	}
	if c.DB.Port < 1 || c.DB.Port > 65535 {
		errs = append(errs, fmt.Sprintf("VERA_DB_PORT must be between 1 and 65535, got %d", c.DB.Port))
	}
	if strings.TrimSpace(c.DB.User) == "" {
		errs = append(errs, "VERA_DB_USER must not be empty")
	}
	if strings.TrimSpace(c.DB.Name) == "" {
		errs = append(errs, "VERA_DB_NAME must not be empty")
	}
	if c.DB.MaxConns < 1 {
		errs = append(errs, fmt.Sprintf("VERA_DB_MAX_CONNS must be at least 1, got %d", c.DB.MaxConns))
	}
	if c.DB.MinConns < 0 {
		errs = append(errs, fmt.Sprintf("VERA_DB_MIN_CONNS must not be negative, got %d", c.DB.MinConns))
	}
	if c.DB.MinConns > c.DB.MaxConns {
		errs = append(errs, fmt.Sprintf(
			"VERA_DB_MIN_CONNS (%d) must not exceed VERA_DB_MAX_CONNS (%d)",
			c.DB.MinConns, c.DB.MaxConns,
		))
	}
	if c.DB.ConnectTimeout <= 0 {
		errs = append(errs, "VERA_DB_CONNECT_TIMEOUT must be positive")
	}
	if !validSSLMode(c.DB.SSLMode) {
		errs = append(errs, fmt.Sprintf(
			"VERA_DB_SSLMODE must be one of disable, allow, prefer, require, verify-ca, verify-full; got %q",
			c.DB.SSLMode,
		))
	}

	if c.Identity.SessionTTL <= 0 {
		errs = append(errs, "VERA_IDENTITY_SESSION_TTL must be positive")
	}
	if c.Identity.SessionTouchInterval <= 0 {
		errs = append(errs, "VERA_IDENTITY_SESSION_TOUCH_INTERVAL must be positive")
	}
	if c.Identity.SessionTouchInterval > c.Identity.SessionTTL {
		errs = append(errs, "VERA_IDENTITY_SESSION_TOUCH_INTERVAL must not exceed VERA_IDENTITY_SESSION_TTL")
	}
	if c.Identity.MaxConcurrentHashes < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_IDENTITY_MAX_CONCURRENT_HASHES must be at least 1, got %d",
			c.Identity.MaxConcurrentHashes,
		))
	}

	if c.CinemaRoom.InviteTTL <= 0 {
		errs = append(errs, "VERA_CINEMAROOM_INVITE_TTL must be positive")
	}

	if c.Catalog.DefaultPageSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_CATALOG_DEFAULT_PAGE_SIZE must be at least 1, got %d",
			c.Catalog.DefaultPageSize,
		))
	}
	if c.Catalog.MaxPageSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_CATALOG_MAX_PAGE_SIZE must be at least 1, got %d",
			c.Catalog.MaxPageSize,
		))
	}
	if c.Catalog.DefaultPageSize > c.Catalog.MaxPageSize {
		errs = append(errs, fmt.Sprintf(
			"VERA_CATALOG_DEFAULT_PAGE_SIZE (%d) must not exceed VERA_CATALOG_MAX_PAGE_SIZE (%d)",
			c.Catalog.DefaultPageSize, c.Catalog.MaxPageSize,
		))
	}

	if c.Viewing.DefaultPageSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_VIEWING_DEFAULT_PAGE_SIZE must be at least 1, got %d",
			c.Viewing.DefaultPageSize,
		))
	}
	if c.Viewing.MaxPageSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_VIEWING_MAX_PAGE_SIZE must be at least 1, got %d",
			c.Viewing.MaxPageSize,
		))
	}
	if c.Viewing.DefaultPageSize > c.Viewing.MaxPageSize {
		errs = append(errs, fmt.Sprintf(
			"VERA_VIEWING_DEFAULT_PAGE_SIZE (%d) must not exceed VERA_VIEWING_MAX_PAGE_SIZE (%d)",
			c.Viewing.DefaultPageSize, c.Viewing.MaxPageSize,
		))
	}

	if c.Chat.DefaultPageSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_CHAT_DEFAULT_PAGE_SIZE must be at least 1, got %d",
			c.Chat.DefaultPageSize,
		))
	}
	if c.Chat.MaxPageSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_CHAT_MAX_PAGE_SIZE must be at least 1, got %d",
			c.Chat.MaxPageSize,
		))
	}
	if c.Chat.DefaultPageSize > c.Chat.MaxPageSize {
		errs = append(errs, fmt.Sprintf(
			"VERA_CHAT_DEFAULT_PAGE_SIZE (%d) must not exceed VERA_CHAT_MAX_PAGE_SIZE (%d)",
			c.Chat.DefaultPageSize, c.Chat.MaxPageSize,
		))
	}

	if c.Realtime.WriteQueueSize < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_REALTIME_WRITE_QUEUE_SIZE must be at least 1, got %d",
			c.Realtime.WriteQueueSize,
		))
	}
	if c.Realtime.MaxInboundBytes < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_REALTIME_MAX_INBOUND_BYTES must be at least 1, got %d",
			c.Realtime.MaxInboundBytes,
		))
	}
	if c.Realtime.PingInterval <= 0 {
		errs = append(errs, "VERA_REALTIME_PING_INTERVAL must be positive")
	}
	if c.Realtime.ControlRatePerSecond < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_REALTIME_CONTROL_RATE_PER_SECOND must be at least 1, got %d",
			c.Realtime.ControlRatePerSecond,
		))
	}
	if c.Realtime.ControlBurst < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_REALTIME_CONTROL_BURST must be at least 1, got %d",
			c.Realtime.ControlBurst,
		))
	}
	if c.Realtime.ReconcileInterval <= 0 {
		errs = append(errs, "VERA_REALTIME_RECONCILE_INTERVAL must be positive")
	}
	if c.Realtime.MaxSubscriptionsPerConnection < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_REALTIME_MAX_SUBSCRIPTIONS must be at least 1, got %d",
			c.Realtime.MaxSubscriptionsPerConnection,
		))
	}

	if strings.TrimSpace(c.Media.StorageRoot) == "" {
		errs = append(errs, "VERA_MEDIA_STORAGE_ROOT must not be empty")
	}
	if c.Media.MaxUploadBytes < 1 {
		errs = append(errs, fmt.Sprintf(
			"VERA_MEDIA_MAX_UPLOAD_BYTES must be at least 1, got %d",
			c.Media.MaxUploadBytes,
		))
	}

	// A production server must never expose the payment simulator. The default
	// already disables it outside development/test, but an explicit
	// VERA_BILLING_SIMULATOR_ENABLED=true must not be able to override that for
	// production: the simulator can mark an arbitrary payment as paid, so the
	// only safe production configuration is "off". This is a hard startup error
	// rather than a warning, so a misconfigured deploy fails loudly.
	if isProductionEnv(c.Env) && c.Billing.SimulatorEnabled {
		errs = append(errs, "VERA_BILLING_SIMULATOR_ENABLED must not be enabled in production")
	}

	// A production server must never run with content-licence enforcement
	// deferred: with the checks off, a film with no licence at all could be
	// selected and watched. The default already keeps the checks on outside
	// development/test, but an explicit VERA_LICENSING_DEFER_CHECKS=true must
	// not be able to override that for production: the only safe production
	// configuration is "enforced". This is a hard startup error rather than a
	// warning, so a misconfigured deploy fails loudly.
	if isProductionEnv(c.Env) && c.Licensing.DeferChecks {
		errs = append(errs, "VERA_LICENSING_DEFER_CHECKS must not be enabled in production")
	}

	return errs
}

// isProductionEnv reports whether an environment value names production. The
// comparison is case-insensitive and tolerant of surrounding whitespace, so a
// value like "Production" still counts; only an exact "production" (ignoring
// case and spaces) matches.
func isProductionEnv(env string) bool {
	return strings.EqualFold(strings.TrimSpace(env), envProduction)
}

// envProduction is the environment value that names a production deployment.
const envProduction = "production"

// simulatorDefault reports whether the payment simulator is enabled by default
// for an environment. It is enabled only for development and test environments;
// every other environment (production above all) defaults to disabled, so a
// deployed server never exposes the simulator unless it is explicitly forced on.
func simulatorDefault(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "development", "test":
		return true
	default:
		return false
	}
}

// licensingDeferDefault reports whether content-licence enforcement is deferred
// by default for an environment. Like the payment simulator it is enabled only
// for development and test; every other environment (production above all)
// defaults to enforced, so a deployed server never turns licence checking off
// unless it is explicitly forced on.
func licensingDeferDefault(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "development", "test":
		return true
	default:
		return false
	}
}

func validSSLMode(mode string) bool {
	switch mode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
		return true
	default:
		return false
	}
}

// loader reads environment variables and records any problems instead of
// failing immediately, so all configuration mistakes are reported together.
type loader struct {
	errs []string
}

func (l *loader) fail(format string, args ...any) {
	l.errs = append(l.errs, fmt.Sprintf(format, args...))
}

// withDefault returns the environment value, or def when the variable is
// unset or empty.
func (l *loader) withDefault(key, def string) string {
	if v, ok := lookup(key); ok {
		return v
	}
	return def
}

// required returns the environment value and records an error when it is
// unset or empty.
func (l *loader) required(key string) string {
	v, ok := lookup(key)
	if !ok {
		l.fail("%s is required", key)
	}
	return v
}

// optional returns the environment value as-is; an unset variable yields "".
func (l *loader) optional(key string) string {
	v, _ := os.LookupEnv(key)
	return v
}

func (l *loader) integer(key string, def int) int {
	v, ok := lookup(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		l.fail("%s must be an integer, got %q", key, v)
		return def
	}
	return n
}

func (l *loader) int32(key string, def int32) int32 {
	v, ok := lookup(key)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		l.fail("%s must be an integer, got %q", key, v)
		return def
	}
	return int32(n)
}

// int64 reads a positive-size integer (for example a byte count) with a default.
func (l *loader) int64(key string, def int64) int64 {
	v, ok := lookup(key)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		l.fail("%s must be an integer, got %q", key, v)
		return def
	}
	return n
}

// boolDefault reads a boolean with a default. It accepts the values
// strconv.ParseBool accepts (1/t/T/TRUE/true/True/0/f/F/FALSE/false/False). A
// malformed value is recorded as a configuration error.
func (l *loader) boolDefault(key string, def bool) bool {
	v, ok := lookup(key)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		l.fail("%s must be a boolean, got %q", key, v)
		return def
	}
	return b
}

func (l *loader) duration(key string, def time.Duration) time.Duration {
	v, ok := lookup(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		l.fail("%s must be a duration such as \"10s\" or \"1m\", got %q", key, v)
		return def
	}
	return d
}

// lookup returns the trimmed environment value and whether it is considered
// present. An unset or whitespace-only variable is treated as absent.
func lookup(key string) (string, bool) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return "", false
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", false
	}
	return v, true
}

// commaSeparated returns a list of non-empty, trimmed items from an environment
// variable whose value is a comma-separated list. An unset or empty variable
// yields nil. It is used for configuration lists such as the bootstrap admin
// emails; it adds no dependency.
func (l *loader) commaSeparated(key string) []string {
	v, ok := lookup(key)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}
