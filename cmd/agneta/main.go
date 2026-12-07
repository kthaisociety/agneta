// Command agneta runs the agneta MCP server until it receives SIGINT or SIGTERM.
package main

import (
	"context"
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

// start reads the settings, binds the port, connects to Postgres and serves until ctx is cancelled.
// Each step can stop startup, in that order: settings, port, database.
func start(ctx context.Context, getenv func(string) string, logger *slog.Logger) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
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
	return server.Serve(ctx, listener, handler(logger, saveTo(pool)), logger)
}

// handler wires every route the service answers.
func handler(logger *slog.Logger, save mcpserver.SaveFunc) http.Handler {
	return server.Routes(mcpserver.Handler(logger, save))
}

func saveTo(pool *pgxpool.Pool) mcpserver.SaveFunc {
	return func(ctx context.Context, report interview.Report) (int64, error) {
		return db.SaveReport(ctx, pool, report)
	}
}