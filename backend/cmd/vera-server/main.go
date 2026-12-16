// Command vera-server is the Vera backend HTTP server.
//
// Startup sequence:
//  1. load configuration from the environment;
//  2. initialise structured logging;
//  3. open the PostgreSQL pool and verify connectivity;
//  4. apply pending migrations;
//  5. start the HTTP server.
//
// On SIGINT or SIGTERM the server performs a graceful shutdown with a bounded
// timeout and then closes the database pool.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/PavelKunavin/Vera/backend/internal/billing"
	billinghttp "github.com/PavelKunavin/Vera/backend/internal/billing/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/catalog"
	cataloghttp "github.com/PavelKunavin/Vera/backend/internal/catalog/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/chat"
	chathttp "github.com/PavelKunavin/Vera/backend/internal/chat/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/cinemaroom"
	cinemaroomhttp "github.com/PavelKunavin/Vera/backend/internal/cinemaroom/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/health"
	"github.com/PavelKunavin/Vera/backend/internal/identity"
	identityhttp "github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/licensing"
	"github.com/PavelKunavin/Vera/backend/internal/media"
	mediahttp "github.com/PavelKunavin/Vera/backend/internal/media/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/platform/blobstore"
	"github.com/PavelKunavin/Vera/backend/internal/platform/config"
	"github.com/PavelKunavin/Vera/backend/internal/platform/database"
	"github.com/PavelKunavin/Vera/backend/internal/platform/httpserver"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/outbox"
	"github.com/PavelKunavin/Vera/backend/internal/realtime"
	"github.com/PavelKunavin/Vera/backend/internal/viewing"
	viewinghttp "github.com/PavelKunavin/Vera/backend/internal/viewing/httpapi"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

// exitError carries a message that run already logged, so main can exit with
// a non-zero status without logging twice.
type exitError struct{ msg string }

func (e exitError) Error() string { return e.msg }

func main() {
	os.Exit(run())
}

func run() int {
	cfg, err := config.Load()
	if err != nil {
		// Logging is not configured yet, so write to stderr directly.
		os.Stderr.WriteString("vera-server: " + err.Error() + "\n")
		return 1
	}

	logger := newLogger(cfg.Env)
	slog.SetDefault(logger)

	if err := serve(cfg, logger); err != nil {
		var exit exitError
		if errors.As(err, &exit) {
			return 1
		}
		logger.Error("server stopped with error", "error", err)
		return 1
	}
	return 0
}

// serve wires the application together and blocks until it is asked to stop.
// It returns nil after a clean shutdown and an exitError for startup failures
// that were already logged with full context.
func serve(cfg config.Config, logger *slog.Logger) error {
	ctx := context.Background()

	logger.Info("starting vera-server",
		"env", cfg.Env,
		"http_addr", cfg.HTTPAddr,
		"database", cfg.DB.SafeSummary(),
	)

	pool, err := database.Open(ctx, cfg.DB)
	if err != nil {
		logger.Error("connect to database", "error", err, "database", cfg.DB.SafeSummary())
		return exitError{msg: "database connection failed"}
	}
	defer pool.Close()

	runner := migration.New(pool, migrations.FS, logger)
	applied, err := runner.Run(ctx)
	if err != nil {
		logger.Error("apply migrations", "error", err)
		return exitError{msg: "migrations failed"}
	}
	if len(applied) == 0 {
		logger.Info("no pending migrations")
	} else {
		logger.Info("migrations applied", "count", len(applied), "names", applied)
	}

	handlers := health.New(pool, logger, cfg.HTTPReadyTimeout)

	identityService := identity.NewService(pool, identity.Config{
		SessionTTL:           cfg.Identity.SessionTTL,
		SessionTouchInterval: cfg.Identity.SessionTouchInterval,
		MaxConcurrentHashes:  cfg.Identity.MaxConcurrentHashes,
	}, logger)
	identityRouter := identityhttp.New(identityService, logger)

	// Trusted, out-of-band admin bootstrap: promote configured accounts to the
	// admin role at startup. An unknown email is a no-op, so this never creates
	// a privileged account; it only elevates an account that already exists.
	// Public registration never grants admin.
	for _, email := range cfg.Identity.BootstrapAdminEmails {
		if _, err := identityService.PromoteToAdmin(ctx, email); err != nil {
			logger.Warn("bootstrap admin promotion failed", "email", email, "error", err)
		}
	}

	cinemaroomService := cinemaroom.NewService(pool, cinemaroom.Config{
		InviteTTL:            cfg.CinemaRoom.InviteTTL,
		DeferLicensingChecks: cfg.Licensing.DeferChecks,
	}, logger)
	cinemaroomRouter := cinemaroomhttp.New(cinemaroomService, identityService, logger)
	// The room member list is enriched with member emails through the identity
	// module's read-only directory (bounded to members of the same room).
	cinemaroomRouter.SetAccountDirectory(identityService)

	licensingService := licensing.NewService(pool, logger)

	// The catalog's administrative write operations validate a film's
	// licence-terms binding through the licensing module, so licensing is
	// constructed first.
	catalogService := catalog.NewService(pool, catalog.Config{
		DefaultPageSize: cfg.Catalog.DefaultPageSize,
		MaxPageSize:     cfg.Catalog.MaxPageSize,
		Licensing:       licensingService,
	}, logger)
	catalogRouter := cataloghttp.New(catalogService, identityService, logger)

	// Media: the blobstore holds the bytes on the filesystem; the media service
	// holds only small metadata in PostgreSQL. The storage root is an
	// application-owned directory from configuration, never a shared temp
	// directory. Any orphaned temporary uploads from a previous crash are swept
	// at startup.
	blobFS, err := blobstore.NewFileStore(cfg.Media.StorageRoot)
	if err != nil {
		logger.Error("initialise media storage", "error", err, "root", cfg.Media.StorageRoot)
		return exitError{msg: "media storage initialisation failed"}
	}
	if removed, cerr := blobFS.CleanupTemp(); cerr != nil {
		logger.Warn("media storage temp cleanup failed", "error", cerr)
	} else if removed > 0 {
		logger.Info("media storage temp cleanup", "removed", removed)
	}
	mediaService := media.NewService(pool, blobFS, media.Config{
		MaxUploadBytes: cfg.Media.MaxUploadBytes,
	}, logger)

	billingService := billing.NewService(pool, billing.Config{}, logger)

	viewingService := viewing.NewService(pool, cinemaroomService, catalogService, licensingService, billingService, viewing.Config{
		DefaultPageSize:      cfg.Viewing.DefaultPageSize,
		MaxPageSize:          cfg.Viewing.MaxPageSize,
		DeferLicensingChecks: cfg.Licensing.DeferChecks,
	}, logger)
	viewingRouter := viewinghttp.New(viewingService, identityService, logger)

	// The cinema room validates a film selection through the catalog and
	// licensing modules, and freezes the selection while a viewing session is
	// running. The session-activity collaborator is wired after viewing exists,
	// breaking the construction cycle (viewing already depends on cinemaroom).
	cinemaroomService.SetSelectionCollaborators(catalogService, licensingService)
	cinemaroomService.SetSessionActivity(viewingService)

	// The billing HTTP adapter exposes the payment simulator. It is created
	// after viewing because it uses viewing's public interface to authorise a
	// payer against a session's organiser; billing itself stays independent of
	// viewing (the adapter composes them). The simulator's outcome endpoints are
	// enabled only in development/test; in production they are not registered at
	// all, so a deployed server can never let a client mark a payment as paid.
	billingRouter := billinghttp.New(billingService, viewingService, identityService, logger,
		billinghttp.WithSimulatorEnabled(cfg.Billing.SimulatorEnabled))
	if !cfg.Billing.SimulatorEnabled {
		logger.Info("payment simulator disabled", "env", cfg.Env)
	}

	// The media router serves posters (public) and the video of a running
	// session (session participants only, licence-gated by construction). It is
	// created after viewing because it resolves a session through viewing's
	// public interface.
	mediaRouter := mediahttp.New(mediaService, catalogService, viewingService, identityService, logger)

	chatService := chat.NewService(pool, cinemaroomService, chat.Config{
		DefaultPageSize: cfg.Chat.DefaultPageSize,
		MaxPageSize:     cfg.Chat.MaxPageSize,
	}, logger)
	chatRouter := chathttp.New(chatService, identityService, logger)

	realtimeAccess := realtime.NewModuleAccess(cinemaroomService, viewingService)
	realtimeServer := realtime.NewServer(identityService, realtimeAccess, realtime.Config{
		WriteQueueSize:                cfg.Realtime.WriteQueueSize,
		MaxInboundBytes:               int64(cfg.Realtime.MaxInboundBytes),
		PingInterval:                  cfg.Realtime.PingInterval,
		ControlRatePerSecond:          float64(cfg.Realtime.ControlRatePerSecond),
		ControlBurst:                  cfg.Realtime.ControlBurst,
		ReconcileInterval:             cfg.Realtime.ReconcileInterval,
		MaxSubscriptionsPerConnection: cfg.Realtime.MaxSubscriptionsPerConnection,
	}, logger)

	// The outbox is delivered promptly by listening for commit notifications; a
	// failure to listen is not fatal, because the delivery loop also reconciles
	// on a timer and would still deliver every committed event.
	var outboxListener realtime.OutboxListener
	notifyListener, err := outbox.NewListener(ctx, pool, logger)
	if err != nil {
		logger.Warn("realtime notification listener unavailable; using the reconcile timer only", "error", err)
	} else {
		outboxListener = notifyListener
		defer notifyListener.Close()
	}
	realtimeServer.SetDeliverer(outbox.NewStore(pool), outboxListener)

	// The delivery loop runs for the life of the process and is stopped on
	// shutdown by cancelling its context.
	realtimeCtx, stopRealtime := context.WithCancel(ctx)
	defer stopRealtime()
	// Hijacked WebSocket connections are not tracked by http.Server.Shutdown,
	// so they are closed explicitly to make sure none outlives the process.
	defer realtimeServer.CloseAll()
	go realtimeServer.Run(realtimeCtx)

	server := httpserver.New(
		cfg.HTTPAddr,
		cfg.HTTPReadTimeout,
		cfg.HTTPWriteTimeout,
		cfg.HTTPIdleTimeout,
		handlers,
		logger,
		identityRouter,
		cinemaroomRouter,
		catalogRouter,
		viewingRouter,
		billingRouter,
		mediaRouter,
		chatRouter,
		realtimeServer,
	)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve()
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-serveErr:
		// The server failed to start or stopped on its own.
		if err != nil {
			return err
		}
		return nil
	case sig := <-stop:
		logger.Info("shutdown signal received", "signal", sig.String())
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTPShutdownTimeout)
	defer cancel()

	// Stop the delivery loop first so it stops handing frames to connections
	// that are about to go away.
	stopRealtime()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		// Closing the pool still happens through defer.
		return nil
	}

	if err := <-serveErr; err != nil {
		logger.Error("http server stopped with error", "error", err)
		return err
	}

	logger.Info("server stopped cleanly")
	return nil
}

// newLogger builds the structured logger. Development uses human-readable
// text; any other environment uses JSON suitable for log collection.
func newLogger(env string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}

	if env == "development" {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}
