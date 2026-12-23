// Command agneta runs the agneta MCP server until it receives SIGINT or SIGTERM.
package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"github.com/kthaisociety/agneta/internal/config"
	"github.com/kthaisociety/agneta/internal/db"
	"github.com/kthaisociety/agneta/internal/interview"
	"github.com/kthaisociety/agneta/internal/mcpserver"
	"github.com/kthaisociety/agneta/internal/server"
	"github.com/kthaisociety/agneta/internal/signin"
)

func main() {
	_ = godotenv.Load() // Best effort: a container has no .env.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Getenv, os.Stderr))
}

// run starts the service and returns its exit code, logging one line saying why if startup or serving fails.
func run(ctx context.Context, getenv func(string) string, stderr io.Writer) int {
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	if err := start(ctx, getenv, logger); err != nil {
		logger.Error("cannot run", "err", err)
		return 1
	}
	return 0
}

// start reads the settings, binds the port, connects to Postgres, applies the migrations it doesn't have yet
// and serves until ctx is cancelled. Each step can stop startup, in that order: settings, sign-in mode, port,
// database, migrations.
func start(ctx context.Context, getenv func(string) string, logger *slog.Logger) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	// The warnings go on every line rather than one extra line, so a failed start still logs exactly one line.
	switch {
	case cfg.AuthDisabled:
		logger = logger.With("sign_in", "DISABLED, local work only")
	case cfg.IdentityFake:
		logger = logger.With("identity", "FAKE, local work, demos and staging only")
	default:
		return errors.New("IDENTITY_FAKE must be true: the identity-service client isn't built yet (IT-125)")
	}
	listener, err := server.Listen(cfg)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		listener.Close()
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, logger); err != nil {
		listener.Close()
		return err
	}
	return server.Serve(ctx, listener, handler(cfg, logger, pool, saveTo(pool)), logger)
}

// handler wires every route the service answers, saving reports with save. With sign-in on, /mcp needs a
// token and the sign-in routes are added; every other path falls through to server.Routes. Sign-in keeps its
// grants, tokens and codes in pool's database, so a new handler on the same database (a restart, or another
// replica) honours everything an earlier one gave out. With sign-in off, pool is not used and may be nil.
func handler(cfg config.Config, logger *slog.Logger, pool *pgxpool.Pool, save mcpserver.SaveFunc) http.Handler {
	if cfg.AuthDisabled {
		return server.Routes(mcpserver.Handler(logger, nil, save))
	}
	// The fake is the only Identity until the real identity-service client exists; start refuses to run
	// with sign-in on and IDENTITY_FAKE off.
	fake := signin.Fake{}
	sv := signin.New(logger, cfg.PublicURL, pool, fake, cfg.AllowedEmailDomain)
	mcp := mcpserver.Handler(logger, sv.Author, save)
	mux := http.NewServeMux()
	fake.Register(mux)
	sv.Register(mux)
	mux.Handle("/", server.Routes(sv.Protect(mcp)))
	return mux
}

// saveTo returns a SaveFunc that stores reports in pool.
func saveTo(pool *pgxpool.Pool) mcpserver.SaveFunc {
	return func(ctx context.Context, report interview.Report) (int64, error) {
		return db.SaveReport(ctx, pool, report)
	}
}
