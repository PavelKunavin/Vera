package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

// setEnv sets the given environment variables for the duration of a test and
// restores the previous values afterwards.
func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for k, v := range kv {
		prev, had := os.LookupEnv(k)
		if err := os.Setenv(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(k, prev)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
}

// clearEnv unsets every config key for the duration of a test so defaults and
// required checks can be exercised deterministically.
func clearEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"VERA_ENV", "VERA_HTTP_ADDR",
		"VERA_HTTP_READ_TIMEOUT", "VERA_HTTP_WRITE_TIMEOUT",
		"VERA_HTTP_IDLE_TIMEOUT", "VERA_HTTP_SHUTDOWN_TIMEOUT", "VERA_HTTP_READY_TIMEOUT",
		"VERA_DB_HOST", "VERA_DB_PORT", "VERA_DB_USER", "VERA_DB_PASSWORD",
		"VERA_DB_NAME", "VERA_DB_SSLMODE", "VERA_DB_MAX_CONNS",
		"VERA_DB_MIN_CONNS", "VERA_DB_CONNECT_TIMEOUT",
		"VERA_IDENTITY_SESSION_TTL", "VERA_IDENTITY_SESSION_TOUCH_INTERVAL",
		"VERA_IDENTITY_MAX_CONCURRENT_HASHES",
		"VERA_CINEMAROOM_INVITE_TTL",
		"VERA_CATALOG_DEFAULT_PAGE_SIZE", "VERA_CATALOG_MAX_PAGE_SIZE",
		"VERA_VIEWING_DEFAULT_PAGE_SIZE", "VERA_VIEWING_MAX_PAGE_SIZE",
		"VERA_CHAT_DEFAULT_PAGE_SIZE", "VERA_CHAT_MAX_PAGE_SIZE",
		"VERA_REALTIME_WRITE_QUEUE_SIZE", "VERA_REALTIME_MAX_INBOUND_BYTES",
		"VERA_REALTIME_PING_INTERVAL", "VERA_REALTIME_CONTROL_RATE_PER_SECOND",
		"VERA_REALTIME_CONTROL_BURST", "VERA_REALTIME_RECONCILE_INTERVAL",
		"VERA_REALTIME_MAX_SUBSCRIPTIONS",
	}
	for _, k := range keys {
		prev, had := os.LookupEnv(k)
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("unset %s: %v", k, err)
		}
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(k, prev)
			}
		})
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_DB_USER": "vera",
		"VERA_DB_NAME": "vera",
	})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Env != "development" {
		t.Errorf("Env = %q, want development", cfg.Env)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
	}
	if cfg.HTTPReadTimeout != 10*time.Second {
		t.Errorf("HTTPReadTimeout = %v, want 10s", cfg.HTTPReadTimeout)
	}
	if cfg.HTTPWriteTimeout != 15*time.Second {
		t.Errorf("HTTPWriteTimeout = %v, want 15s", cfg.HTTPWriteTimeout)
	}
	if cfg.HTTPIdleTimeout != 60*time.Second {
		t.Errorf("HTTPIdleTimeout = %v, want 60s", cfg.HTTPIdleTimeout)
	}
	if cfg.HTTPShutdownTimeout != 10*time.Second {
		t.Errorf("HTTPShutdownTimeout = %v, want 10s", cfg.HTTPShutdownTimeout)
	}
	if cfg.DB.Host != "127.0.0.1" {
		t.Errorf("DB.Host = %q, want 127.0.0.1", cfg.DB.Host)
	}
	if cfg.DB.Port != 5432 {
		t.Errorf("DB.Port = %d, want 5432", cfg.DB.Port)
	}
	if cfg.DB.SSLMode != "disable" {
		t.Errorf("DB.SSLMode = %q, want disable", cfg.DB.SSLMode)
	}
	if cfg.DB.MaxConns != 10 {
		t.Errorf("DB.MaxConns = %d, want 10", cfg.DB.MaxConns)
	}
	if cfg.DB.MinConns != 1 {
		t.Errorf("DB.MinConns = %d, want 1", cfg.DB.MinConns)
	}
	if cfg.DB.ConnectTimeout != 5*time.Second {
		t.Errorf("DB.ConnectTimeout = %v, want 5s", cfg.DB.ConnectTimeout)
	}
	if cfg.Identity.SessionTTL != 30*24*time.Hour {
		t.Errorf("Identity.SessionTTL = %v, want 720h", cfg.Identity.SessionTTL)
	}
	if cfg.Identity.SessionTouchInterval != 5*time.Minute {
		t.Errorf("Identity.SessionTouchInterval = %v, want 5m", cfg.Identity.SessionTouchInterval)
	}
	if cfg.Identity.MaxConcurrentHashes != 2 {
		t.Errorf("Identity.MaxConcurrentHashes = %d, want 2", cfg.Identity.MaxConcurrentHashes)
	}
	if cfg.CinemaRoom.InviteTTL != 7*24*time.Hour {
		t.Errorf("CinemaRoom.InviteTTL = %v, want 168h", cfg.CinemaRoom.InviteTTL)
	}
	if cfg.Catalog.DefaultPageSize != 20 {
		t.Errorf("Catalog.DefaultPageSize = %d, want 20", cfg.Catalog.DefaultPageSize)
	}
	if cfg.Catalog.MaxPageSize != 100 {
		t.Errorf("Catalog.MaxPageSize = %d, want 100", cfg.Catalog.MaxPageSize)
	}
	if cfg.Viewing.DefaultPageSize != 20 {
		t.Errorf("Viewing.DefaultPageSize = %d, want 20", cfg.Viewing.DefaultPageSize)
	}
	if cfg.Viewing.MaxPageSize != 100 {
		t.Errorf("Viewing.MaxPageSize = %d, want 100", cfg.Viewing.MaxPageSize)
	}
	if cfg.Chat.DefaultPageSize != 50 {
		t.Errorf("Chat.DefaultPageSize = %d, want 50", cfg.Chat.DefaultPageSize)
	}
	if cfg.Chat.MaxPageSize != 100 {
		t.Errorf("Chat.MaxPageSize = %d, want 100", cfg.Chat.MaxPageSize)
	}
	if cfg.Realtime.WriteQueueSize != 64 {
		t.Errorf("Realtime.WriteQueueSize = %d, want 64", cfg.Realtime.WriteQueueSize)
	}
	if cfg.Realtime.MaxInboundBytes != 4096 {
		t.Errorf("Realtime.MaxInboundBytes = %d, want 4096", cfg.Realtime.MaxInboundBytes)
	}
	if cfg.Realtime.PingInterval != 30*time.Second {
		t.Errorf("Realtime.PingInterval = %v, want 30s", cfg.Realtime.PingInterval)
	}
	if cfg.Realtime.ControlRatePerSecond != 5 {
		t.Errorf("Realtime.ControlRatePerSecond = %d, want 5", cfg.Realtime.ControlRatePerSecond)
	}
	if cfg.Realtime.ControlBurst != 10 {
		t.Errorf("Realtime.ControlBurst = %d, want 10", cfg.Realtime.ControlBurst)
	}
	if cfg.Realtime.ReconcileInterval != 5*time.Second {
		t.Errorf("Realtime.ReconcileInterval = %v, want 5s", cfg.Realtime.ReconcileInterval)
	}
	if cfg.Realtime.MaxSubscriptionsPerConnection != 100 {
		t.Errorf("Realtime.MaxSubscriptionsPerConnection = %d, want 100", cfg.Realtime.MaxSubscriptionsPerConnection)
	}
	if cfg.Media.StorageRoot != "media" {
		t.Errorf("Media.StorageRoot = %q, want media", cfg.Media.StorageRoot)
	}
	if cfg.Media.MaxUploadBytes != 2*1024*1024*1024 {
		t.Errorf("Media.MaxUploadBytes = %d, want 2GiB", cfg.Media.MaxUploadBytes)
	}
	// The development environment is the default, so the simulator is enabled
	// by default there.
	if !cfg.Billing.SimulatorEnabled {
		t.Error("Billing.SimulatorEnabled = false, want true in development")
	}
}

// TestLoadSimulatorDisabledInProduction proves the payment simulator defaults to
// disabled outside development/test, so a production server never exposes it.
func TestLoadSimulatorDisabledInProduction(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":     "production",
		"VERA_DB_USER": "vera",
		"VERA_DB_NAME": "vera",
	})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Billing.SimulatorEnabled {
		t.Error("Billing.SimulatorEnabled = true in production, want false")
	}
}

// TestLoadSimulatorRejectedInProduction proves the gate is hard in production:
// explicitly forcing the simulator on is refused by Load rather than silently
// accepted. Production must never expose an endpoint that can mark a payment as
// paid, so a misconfigured deploy fails at startup.
func TestLoadSimulatorRejectedInProduction(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                       "production",
		"VERA_DB_USER":                   "vera",
		"VERA_DB_NAME":                   "vera",
		"VERA_BILLING_SIMULATOR_ENABLED": "true",
	})

	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted an enabled simulator in production")
	}
	if !strings.Contains(err.Error(), "VERA_BILLING_SIMULATOR_ENABLED") {
		t.Errorf("error does not mention VERA_BILLING_SIMULATOR_ENABLED: %v", err)
	}
}

// TestLoadSimulatorProductionCaseInsensitive proves the production check is not
// fooled by casing or surrounding whitespace: a typo such as " Production "
// still counts as production and still refuses an enabled simulator.
func TestLoadSimulatorProductionCaseInsensitive(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                       " Production ",
		"VERA_DB_USER":                   "vera",
		"VERA_DB_NAME":                   "vera",
		"VERA_BILLING_SIMULATOR_ENABLED": "true",
	})

	if _, err := Load(); err == nil {
		t.Fatal("Load accepted an enabled simulator for a production-like VERA_ENV")
	}
}

// TestLoadSimulatorToggleableOutsideProduction proves the simulator can be
// turned off in development/test and on in a non-production environment (for
// example staging), where the outcome endpoints remain available.
func TestLoadSimulatorToggleableOutsideProduction(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                       "development",
		"VERA_DB_USER":                   "vera",
		"VERA_DB_NAME":                   "vera",
		"VERA_BILLING_SIMULATOR_ENABLED": "false",
	})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Billing.SimulatorEnabled {
		t.Error("Billing.SimulatorEnabled = true, want false when explicitly disabled")
	}

	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                       "test",
		"VERA_DB_USER":                   "vera",
		"VERA_DB_NAME":                   "vera",
		"VERA_BILLING_SIMULATOR_ENABLED": "false",
	})
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Billing.SimulatorEnabled {
		t.Error("Billing.SimulatorEnabled = true in test, want false when explicitly disabled")
	}

	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                       "staging",
		"VERA_DB_USER":                   "vera",
		"VERA_DB_NAME":                   "vera",
		"VERA_BILLING_SIMULATOR_ENABLED": "true",
	})
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load returned error for a non-production environment: %v", err)
	}
	if !cfg.Billing.SimulatorEnabled {
		t.Error("Billing.SimulatorEnabled = false in staging, want true when explicitly enabled")
	}
}

// TestLoadSimulatorDefaultPerEnvironment proves the default per environment:
// enabled for development and test, disabled everywhere else (including an
// unknown value, so a typo can never accidentally enable it).
func TestLoadSimulatorDefaultPerEnvironment(t *testing.T) {
	cases := []struct {
		env  string
		want bool
	}{
		{env: "development", want: true},
		{env: "test", want: true},
		{env: "production", want: false},
		{env: "staging", want: false},
		{env: "prod", want: false},
		{env: "DEVELOPMENT", want: true},
		// An empty VERA_ENV is treated as absent and falls back to the
		// development default, so the simulator is enabled.
		{env: "", want: true},
	}
	for _, tc := range cases {
		t.Run("env="+tc.env, func(t *testing.T) {
			clearEnv(t)
			env := map[string]string{
				"VERA_DB_USER": "vera",
				"VERA_DB_NAME": "vera",
			}
			// An empty VERA_ENV is treated as absent, exercising the default.
			if tc.env != "" {
				env["VERA_ENV"] = tc.env
			}
			setEnv(t, env)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.Billing.SimulatorEnabled != tc.want {
				t.Errorf("Billing.SimulatorEnabled = %v, want %v", cfg.Billing.SimulatorEnabled, tc.want)
			}
		})
	}
}

// TestLoadLicensingDeferDefaultPerEnvironment proves content-licence deferral
// follows the same development/test-only rule as the payment simulator: enabled
// for development and test, disabled everywhere else (including an unknown value,
// so a typo can never accidentally turn licence enforcement off).
func TestLoadLicensingDeferDefaultPerEnvironment(t *testing.T) {
	cases := []struct {
		env  string
		want bool
	}{
		{env: "development", want: true},
		{env: "test", want: true},
		{env: "production", want: false},
		{env: "staging", want: false},
		{env: "prod", want: false},
		{env: "DEVELOPMENT", want: true},
		// An empty VERA_ENV is treated as absent and falls back to the
		// development default, so deferral is enabled.
		{env: "", want: true},
	}
	for _, tc := range cases {
		t.Run("env="+tc.env, func(t *testing.T) {
			clearEnv(t)
			env := map[string]string{
				"VERA_DB_USER": "vera",
				"VERA_DB_NAME": "vera",
			}
			if tc.env != "" {
				env["VERA_ENV"] = tc.env
			}
			setEnv(t, env)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.Licensing.DeferChecks != tc.want {
				t.Errorf("Licensing.DeferChecks = %v, want %v", cfg.Licensing.DeferChecks, tc.want)
			}
		})
	}
}

// TestLoadLicensingDeferRejectedInProduction proves the production gate is hard:
// explicitly forcing licence deferral on is refused by Load rather than silently
// accepted. With the checks off a film with no licence could be selected and
// watched, so a misconfigured production deploy must fail at startup.
func TestLoadLicensingDeferRejectedInProduction(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                    "production",
		"VERA_DB_USER":                "vera",
		"VERA_DB_NAME":                "vera",
		"VERA_LICENSING_DEFER_CHECKS": "true",
	})

	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted deferred licence checks in production")
	}
	if !strings.Contains(err.Error(), "VERA_LICENSING_DEFER_CHECKS") {
		t.Errorf("error does not mention VERA_LICENSING_DEFER_CHECKS: %v", err)
	}
}

// TestLoadLicensingDeferToggleableOutsideProduction proves deferral can be
// turned off in development/test and on in a non-production environment (for
// example staging), where the prototype mode is allowed.
func TestLoadLicensingDeferToggleableOutsideProduction(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                    "development",
		"VERA_DB_USER":                "vera",
		"VERA_DB_NAME":                "vera",
		"VERA_LICENSING_DEFER_CHECKS": "false",
	})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Licensing.DeferChecks {
		t.Error("Licensing.DeferChecks = true, want false when explicitly disabled")
	}

	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":                    "staging",
		"VERA_DB_USER":                "vera",
		"VERA_DB_NAME":                "vera",
		"VERA_LICENSING_DEFER_CHECKS": "true",
	})
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load returned error for a non-production environment: %v", err)
	}
	if !cfg.Licensing.DeferChecks {
		t.Error("Licensing.DeferChecks = false in staging, want true when explicitly enabled")
	}
}

// TestLoadMediaOverrides proves the media settings are read from the
// environment and validated.
func TestLoadMediaOverrides(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_DB_USER":                "vera",
		"VERA_DB_NAME":                "vera",
		"VERA_MEDIA_STORAGE_ROOT":     "/var/lib/vera/media",
		"VERA_MEDIA_MAX_UPLOAD_BYTES": "1048576",
	})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Media.StorageRoot != "/var/lib/vera/media" {
		t.Errorf("Media.StorageRoot = %q", cfg.Media.StorageRoot)
	}
	if cfg.Media.MaxUploadBytes != 1048576 {
		t.Errorf("Media.MaxUploadBytes = %d, want 1048576", cfg.Media.MaxUploadBytes)
	}

	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_DB_USER":                "vera",
		"VERA_DB_NAME":                "vera",
		"VERA_MEDIA_MAX_UPLOAD_BYTES": "0",
	})
	if _, err := Load(); err == nil {
		t.Error("Load accepted a non-positive media upload limit")
	}
}

func TestLoadReadsOverrides(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_ENV":               "production",
		"VERA_HTTP_ADDR":         "127.0.0.1:9000",
		"VERA_DB_HOST":           "db.internal",
		"VERA_DB_PORT":           "6543",
		"VERA_DB_USER":           "vera_user",
		"VERA_DB_PASSWORD":       "s3cret",
		"VERA_DB_NAME":           "vera_db",
		"VERA_DB_SSLMODE":        "require",
		"VERA_DB_MAX_CONNS":      "25",
		"VERA_DB_MIN_CONNS":      "4",
		"VERA_HTTP_READ_TIMEOUT": "3s",
	})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Env != "production" {
		t.Errorf("Env = %q, want production", cfg.Env)
	}
	if cfg.HTTPAddr != "127.0.0.1:9000" {
		t.Errorf("HTTPAddr = %q", cfg.HTTPAddr)
	}
	if cfg.HTTPReadTimeout != 3*time.Second {
		t.Errorf("HTTPReadTimeout = %v, want 3s", cfg.HTTPReadTimeout)
	}
	if cfg.DB.Host != "db.internal" || cfg.DB.Port != 6543 {
		t.Errorf("DB host/port = %s/%d", cfg.DB.Host, cfg.DB.Port)
	}
	if cfg.DB.User != "vera_user" || cfg.DB.Password != "s3cret" || cfg.DB.Name != "vera_db" {
		t.Errorf("DB credentials not read correctly")
	}
	if cfg.DB.SSLMode != "require" {
		t.Errorf("DB.SSLMode = %q, want require", cfg.DB.SSLMode)
	}
	if cfg.DB.MaxConns != 25 || cfg.DB.MinConns != 4 {
		t.Errorf("DB conns = %d/%d, want 25/4", cfg.DB.MaxConns, cfg.DB.MinConns)
	}
}

func TestLoadBootstrapAdminEmails(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_DB_USER":                         "vera",
		"VERA_DB_NAME":                         "vera",
		"VERA_IDENTITY_BOOTSTRAP_ADMIN_EMAILS": "admin@example.com, second@example.com ",
	})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"admin@example.com", "second@example.com"}
	if len(cfg.Identity.BootstrapAdminEmails) != len(want) {
		t.Fatalf("emails = %v, want %v", cfg.Identity.BootstrapAdminEmails, want)
	}
	for i, email := range want {
		if cfg.Identity.BootstrapAdminEmails[i] != email {
			t.Errorf("email[%d] = %q, want %q", i, cfg.Identity.BootstrapAdminEmails[i], email)
		}
	}
}

func TestLoadBootstrapAdminEmailsEmptyByDefault(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{
		"VERA_DB_USER": "vera",
		"VERA_DB_NAME": "vera",
	})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Identity.BootstrapAdminEmails) != 0 {
		t.Errorf("emails = %v, want empty (no privileged account by default)", cfg.Identity.BootstrapAdminEmails)
	}
}

func TestLoadMissingRequired(t *testing.T) {
	clearEnv(t)

	_, err := Load()
	if err == nil {
		t.Fatal("Load succeeded, want error for missing required variables")
	}
	msg := err.Error()
	if !strings.Contains(msg, "VERA_DB_USER") {
		t.Errorf("error does not mention VERA_DB_USER: %v", err)
	}
	if !strings.Contains(msg, "VERA_DB_NAME") {
		t.Errorf("error does not mention VERA_DB_NAME: %v", err)
	}
}

func TestLoadInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "port not a number",
			env:  map[string]string{"VERA_DB_PORT": "abc"},
			want: "VERA_DB_PORT",
		},
		{
			name: "port out of range",
			env:  map[string]string{"VERA_DB_PORT": "70000"},
			want: "VERA_DB_PORT",
		},
		{
			name: "max conns not a number",
			env:  map[string]string{"VERA_DB_MAX_CONNS": "many"},
			want: "VERA_DB_MAX_CONNS",
		},
		{
			name: "min greater than max",
			env:  map[string]string{"VERA_DB_MIN_CONNS": "20", "VERA_DB_MAX_CONNS": "5"},
			want: "VERA_DB_MIN_CONNS",
		},
		{
			name: "negative min conns",
			env:  map[string]string{"VERA_DB_MIN_CONNS": "-1"},
			want: "VERA_DB_MIN_CONNS",
		},
		{
			name: "invalid sslmode",
			env:  map[string]string{"VERA_DB_SSLMODE": "sometimes"},
			want: "VERA_DB_SSLMODE",
		},
		{
			name: "invalid duration",
			env:  map[string]string{"VERA_HTTP_READ_TIMEOUT": "ten"},
			want: "VERA_HTTP_READ_TIMEOUT",
		},
		{
			name: "zero duration",
			env:  map[string]string{"VERA_HTTP_IDLE_TIMEOUT": "0s"},
			want: "VERA_HTTP_IDLE_TIMEOUT",
		},
		{
			name: "zero identity session ttl",
			env:  map[string]string{"VERA_IDENTITY_SESSION_TTL": "0s"},
			want: "VERA_IDENTITY_SESSION_TTL",
		},
		{
			name: "touch interval exceeds ttl",
			env: map[string]string{
				"VERA_IDENTITY_SESSION_TTL":            "1m",
				"VERA_IDENTITY_SESSION_TOUCH_INTERVAL": "2m",
			},
			want: "VERA_IDENTITY_SESSION_TOUCH_INTERVAL",
		},
		{
			name: "zero max concurrent hashes",
			env:  map[string]string{"VERA_IDENTITY_MAX_CONCURRENT_HASHES": "0"},
			want: "VERA_IDENTITY_MAX_CONCURRENT_HASHES",
		},
		{
			name: "zero cinemaroom invite ttl",
			env:  map[string]string{"VERA_CINEMAROOM_INVITE_TTL": "0s"},
			want: "VERA_CINEMAROOM_INVITE_TTL",
		},
		{
			name: "zero catalog default page size",
			env:  map[string]string{"VERA_CATALOG_DEFAULT_PAGE_SIZE": "0"},
			want: "VERA_CATALOG_DEFAULT_PAGE_SIZE",
		},
		{
			name: "zero catalog max page size",
			env:  map[string]string{"VERA_CATALOG_MAX_PAGE_SIZE": "0"},
			want: "VERA_CATALOG_MAX_PAGE_SIZE",
		},
		{
			name: "catalog default exceeds max",
			env: map[string]string{
				"VERA_CATALOG_DEFAULT_PAGE_SIZE": "200",
				"VERA_CATALOG_MAX_PAGE_SIZE":     "100",
			},
			want: "VERA_CATALOG_DEFAULT_PAGE_SIZE",
		},
		{
			name: "zero viewing default page size",
			env:  map[string]string{"VERA_VIEWING_DEFAULT_PAGE_SIZE": "0"},
			want: "VERA_VIEWING_DEFAULT_PAGE_SIZE",
		},
		{
			name: "zero viewing max page size",
			env:  map[string]string{"VERA_VIEWING_MAX_PAGE_SIZE": "0"},
			want: "VERA_VIEWING_MAX_PAGE_SIZE",
		},
		{
			name: "viewing default exceeds max",
			env: map[string]string{
				"VERA_VIEWING_DEFAULT_PAGE_SIZE": "200",
				"VERA_VIEWING_MAX_PAGE_SIZE":     "100",
			},
			want: "VERA_VIEWING_DEFAULT_PAGE_SIZE",
		},
		{
			name: "zero chat default page size",
			env:  map[string]string{"VERA_CHAT_DEFAULT_PAGE_SIZE": "0"},
			want: "VERA_CHAT_DEFAULT_PAGE_SIZE",
		},
		{
			name: "zero chat max page size",
			env:  map[string]string{"VERA_CHAT_MAX_PAGE_SIZE": "0"},
			want: "VERA_CHAT_MAX_PAGE_SIZE",
		},
		{
			name: "chat default exceeds max",
			env: map[string]string{
				"VERA_CHAT_DEFAULT_PAGE_SIZE": "200",
				"VERA_CHAT_MAX_PAGE_SIZE":     "100",
			},
			want: "VERA_CHAT_DEFAULT_PAGE_SIZE",
		},
		{
			name: "zero realtime write queue size",
			env:  map[string]string{"VERA_REALTIME_WRITE_QUEUE_SIZE": "0"},
			want: "VERA_REALTIME_WRITE_QUEUE_SIZE",
		},
		{
			name: "zero realtime max inbound bytes",
			env:  map[string]string{"VERA_REALTIME_MAX_INBOUND_BYTES": "0"},
			want: "VERA_REALTIME_MAX_INBOUND_BYTES",
		},
		{
			name: "zero realtime ping interval",
			env:  map[string]string{"VERA_REALTIME_PING_INTERVAL": "0s"},
			want: "VERA_REALTIME_PING_INTERVAL",
		},
		{
			name: "zero realtime control rate",
			env:  map[string]string{"VERA_REALTIME_CONTROL_RATE_PER_SECOND": "0"},
			want: "VERA_REALTIME_CONTROL_RATE_PER_SECOND",
		},
		{
			name: "zero realtime control burst",
			env:  map[string]string{"VERA_REALTIME_CONTROL_BURST": "0"},
			want: "VERA_REALTIME_CONTROL_BURST",
		},
		{
			name: "zero realtime reconcile interval",
			env:  map[string]string{"VERA_REALTIME_RECONCILE_INTERVAL": "0s"},
			want: "VERA_REALTIME_RECONCILE_INTERVAL",
		},
		{
			name: "zero realtime max subscriptions",
			env:  map[string]string{"VERA_REALTIME_MAX_SUBSCRIPTIONS": "0"},
			want: "VERA_REALTIME_MAX_SUBSCRIPTIONS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			env := map[string]string{"VERA_DB_USER": "vera", "VERA_DB_NAME": "vera"}
			for k, v := range tc.env {
				env[k] = v
			}
			setEnv(t, env)

			_, err := Load()
			if err == nil {
				t.Fatal("Load succeeded, want validation error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err.Error(), tc.want)
			}
		})
	}
}

func TestSafeSummaryHidesPassword(t *testing.T) {
	db := Database{
		Host: "db", Port: 5432, User: "vera", Password: "top-secret",
		Name: "vera", SSLMode: "require", MaxConns: 10, MinConns: 2,
	}
	summary := db.SafeSummary()
	if strings.Contains(summary, "top-secret") {
		t.Fatalf("SafeSummary leaked the password: %q", summary)
	}
	if !strings.Contains(summary, "db") || !strings.Contains(summary, "vera") {
		t.Errorf("SafeSummary missing expected fields: %q", summary)
	}
}
