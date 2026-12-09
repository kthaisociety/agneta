package main

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kthaisociety/agneta/internal/db/dbtest"
)

// startupFails runs the service with PORT and databaseURL and returns its exit code and stderr, failing if it
// keeps running.
func startupFails(t *testing.T, port, databaseURL string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	getenv := func(name string) string {
		switch name {
		case "PORT":
			return port
		case "DATABASE_URL":
			return databaseURL
		case "AUTH_DISABLED":
			return "true" // these tests are about startup, not sign-in
		}
		return ""
	}
	code := run(ctx, getenv, &stderr)
	if ctx.Err() != nil {
		t.Fatalf("service with PORT=%q kept running instead of failing", port)
	}
	return code, stderr.String()
}

// unusedPort returns a TCP port on 127.0.0.1 that nothing listens on right now.
func unusedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find an unused port: %v", err)
	}
	defer listener.Close()
	return strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
}

// unreachableDatabaseURL points at a port nothing listens on: startup that gets as far as the database fails there.
func unreachableDatabaseURL(t *testing.T) string {
	return "postgres://agneta:not-a-real-password@127.0.0.1:" + unusedPort(t) + "/agneta?sslmode=disable"
}

// assertOneLineFailure fails unless the exit code is a failure and stderr is one line containing want.
func assertOneLineFailure(t *testing.T, code int, stderr, want string) {
	t.Helper()
	if code == 0 {
		t.Errorf("exit code = 0, want a failure")
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if len(lines) != 1 || lines[0] == "" {
		t.Fatalf("stderr has %d lines, want 1:\n%s", len(lines), stderr)
	}
	if !strings.Contains(lines[0], want) {
		t.Errorf("stderr line %q does not contain %q", lines[0], want)
	}
}

// TestInvalidPortStopsStartup checks that a bad PORT stops startup with one line naming it.
func TestInvalidPortStopsStartup(t *testing.T) {
	for _, port := range []string{"abc", "70000"} {
		t.Run(port, func(t *testing.T) {
			code, stderr := startupFails(t, port, unreachableDatabaseURL(t))
			assertOneLineFailure(t, code, stderr, "PORT")
		})
	}
}

// TestPortInUseStopsStartup checks that a taken port stops startup with one line saying so.
func TestPortInUseStopsStartup(t *testing.T) {
	holder, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("hold a port: %v", err)
	}
	defer holder.Close()
	port := strconv.Itoa(holder.Addr().(*net.TCPAddr).Port)

	code, stderr := startupFails(t, port, unreachableDatabaseURL(t))
	assertOneLineFailure(t, code, stderr, "address already in use")
}

// TestUnreachableDatabaseStopsStartup checks that Postgres not answering stops startup with one line naming
// DATABASE_URL, without the password.
func TestUnreachableDatabaseStopsStartup(t *testing.T) {
	code, stderr := startupFails(t, unusedPort(t), unreachableDatabaseURL(t))
	assertOneLineFailure(t, code, stderr, "DATABASE_URL")
	if strings.Contains(stderr, "not-a-real-password") {
		t.Errorf("stderr shows the database password:\n%s", stderr)
	}
}

// TestFailedMigrationStopsStartup checks that a migration Postgres refuses stops startup with one line, instead
// of serving against a schema that isn't there. A reports table that already exists makes the first one fail.
func TestFailedMigrationStopsStartup(t *testing.T) {
	databaseURL := dbtest.EmptyDatabase(t)
	conn, err := pgx.Connect(context.Background(), databaseURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	_, err = conn.Exec(context.Background(), "CREATE TABLE reports (id integer)")
	conn.Close(context.Background())
	if err != nil {
		t.Fatalf("create a clashing reports table: %v", err)
	}

	code, stderr := startupFails(t, unusedPort(t), databaseURL)
	assertOneLineFailure(t, code, stderr, "cannot migrate the database")
}
