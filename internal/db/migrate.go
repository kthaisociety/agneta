package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var embedded embed.FS

// Migrate applies, in order, every migration in migrations/ that the database doesn't have yet, and logs each
// one it applies. A database that is already up to date is left as it is. goose's Postgres advisory lock makes
// two instances that start together take turns. Migrations only go up: nothing here runs a down migration.
func Migrate(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
	results, err := migrate(ctx, pool)
	if err != nil {
		return fmt.Errorf("cannot migrate the database: %w", err)
	}
	for _, result := range results {
		logger.Info("applied migration", "version", result.Source.Version, "file", result.Source.Path)
	}
	return nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) ([]*goose.MigrationResult, error) {
	migrations, err := fs.Sub(embedded, "migrations")
	if err != nil {
		return nil, err
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, err
	}
	// goose needs a *sql.DB (PCR 0007). Closing it leaves the pool open.
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations, goose.WithSessionLocker(locker))
	if err != nil {
		return nil, err
	}
	return provider.Up(ctx)
}
