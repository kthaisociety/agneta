// Package db connects agneta to its Postgres database (docs/adr/0002).
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const pingLimit = 5 * time.Second

// Open returns a pool for url once Postgres has answered a ping. Errors name DATABASE_URL and never the password.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL is invalid: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, pingLimit)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cannot reach Postgres at DATABASE_URL: %w", err)
	}
	return pool, nil
}
