package db

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kthaisociety/agneta/internal/db/dbtest"
)

// migrateLogs runs Migrate on pool and returns what it logged, failing the test if it fails.
func migrateLogs(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var logs bytes.Buffer
	if err := Migrate(context.Background(), pool, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return logs.String()
}

// TestMigrateCreatesTheSchemaInAnEmptyDatabase checks that Migrate applies every embedded migration to a
// database with no tables, logging each one.
func TestMigrateCreatesTheSchemaInAnEmptyDatabase(t *testing.T) {
	pool, err := Open(context.Background(), dbtest.EmptyDatabase(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(pool.Close)

	logs := migrateLogs(t, pool)

	files, err := embedded.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read the embedded migrations: %v", err)
	}
	for _, file := range files {
		if !strings.Contains(logs, "file="+file.Name()) {
			t.Errorf("Migrate did not log applying %s:\n%s", file.Name(), logs)
		}
	}
	for _, table := range []string{"reports", "records"} {
		var exists bool
		err := pool.QueryRow(context.Background(), "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists)
		if err != nil {
			t.Fatalf("look for table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s does not exist after Migrate", table)
		}
	}
}

// TestMigrateLeavesAnUpToDateDatabaseAlone checks that running Migrate again, as every restart does, applies
// nothing.
func TestMigrateLeavesAnUpToDateDatabaseAlone(t *testing.T) {
	pool, err := Open(context.Background(), dbtest.EmptyDatabase(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(pool.Close)
	migrateLogs(t, pool)

	if logs := migrateLogs(t, pool); logs != "" {
		t.Errorf("second Migrate logged, want nothing applied:\n%s", logs)
	}
}

// TestMigrateTakesTurns checks that two instances starting together against an empty database both start: one
// applies the migrations and the other then finds nothing left to apply.
func TestMigrateTakesTurns(t *testing.T) {
	databaseURL := dbtest.EmptyDatabase(t)
	logs := make(chan string, 2)
	for range 2 {
		pool, err := Open(context.Background(), databaseURL)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(pool.Close)
		go func() {
			var out bytes.Buffer
			if err := Migrate(context.Background(), pool, slog.New(slog.NewTextHandler(&out, nil))); err != nil {
				out.WriteString("Migrate: " + err.Error())
			}
			logs <- out.String()
		}()
	}
	first, second := <-logs, <-logs
	if strings.Contains(first+second, "Migrate: ") {
		t.Fatalf("an instance failed:\n%s\n%s", first, second)
	}
	if (first == "") == (second == "") {
		t.Errorf("want exactly one instance to apply the migrations, got:\n%q\n%q", first, second)
	}
}
