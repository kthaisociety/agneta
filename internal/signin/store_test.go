package signin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kthaisociety/agneta/internal/db"
	"github.com/kthaisociety/agneta/internal/db/dbtest"
)

// quiet is a logger that drops everything, for code under test that logs.
var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// t0 is a fixed "now" so tests can move time forward without waiting.
var t0 = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

// testDatabase creates a new, migrated database and returns its URL. The test is skipped without
// TEST_DATABASE_URL.
func testDatabase(t *testing.T) string {
	t.Helper()
	dbURL := dbtest.EmptyDatabase(t)
	pool := openPool(t, dbURL)
	if err := db.Migrate(context.Background(), pool, quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	pool.Close()
	return dbURL
}

// openPool opens a pool to dbURL: one agneta process, or one replica. It's closed when the test ends.
func openPool(t *testing.T, dbURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// closedPool returns a pool to dbURL that is already closed: Postgres as unreachable as it gets.
func closedPool(t *testing.T, dbURL string) *pgxpool.Pool {
	t.Helper()
	pool := openPool(t, dbURL)
	pool.Close()
	return pool
}

// testStore returns a store on a new, migrated database. The test is skipped without TEST_DATABASE_URL.
func testStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(openPool(t, testDatabase(t)))
}

// addGrant stores a grant for g on s and returns its ID.
func addGrant(t *testing.T, s *Store, g Grant) string {
	t.Helper()
	grantID, err := s.AddGrant(context.Background(), g)
	if err != nil || grantID == "" {
		t.Fatalf("AddGrant = %q, %v; want an ID", grantID, err)
	}
	return grantID
}

// signedIn returns a store with one grant, its ID, and a fresh pair of tokens issued at t0.
func signedIn(t *testing.T) (s *Store, grantID, access, refresh string) {
	t.Helper()
	s = testStore(t)
	grantID = addGrant(t, s, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"})
	access, refresh, err := s.IssueTokens(context.Background(), grantID, t0)
	if err != nil {
		t.Fatalf("IssueTokens: %v", err)
	}
	if access == "" || refresh == "" || access == refresh {
		t.Fatalf("IssueTokens gave access %q and refresh %q, want two different non-empty tokens", access, refresh)
	}
	return s, grantID, access, refresh
}

// TestAccessTokenFindsItsGrant checks the normal case: a fresh access token leads to its grant.
func TestAccessTokenFindsItsGrant(t *testing.T) {
	s, grantID, access, _ := signedIn(t)
	got, ok, err := s.LookupAccess(context.Background(), access, t0.Add(time.Minute))
	if err != nil || !ok || got != grantID {
		t.Errorf("LookupAccess = %q, %v, %v; want %q, true, nil", got, ok, err, grantID)
	}
}

// TestAccessTokenRejections checks every way an access token must fail, besides expiry.
func TestAccessTokenRejections(t *testing.T) {
	s, _, _, refresh := signedIn(t)
	tests := []struct {
		name  string
		token string
	}{
		{"unknown", "not-a-token"},
		{"refresh token used as access", refresh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok, err := s.LookupAccess(context.Background(), tt.token, t0); ok || err != nil {
				t.Errorf("LookupAccess = %q, %v, %v; want refused, nil", got, ok, err)
			}
		})
	}
}

// rawStored reports whether raw appears anywhere in a row of table, in the database at dbURL.
func rawStored(t *testing.T, dbURL, table, raw string) bool {
	t.Helper()
	var found bool
	err := openPool(t, dbURL).QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM `+table+` AS r WHERE r::text LIKE '%' || $1 || '%')`, raw).Scan(&found)
	if err != nil {
		t.Fatalf("query %s: %v", table, err)
	}
	return found
}

// rowCount returns how many rows table has in the database at dbURL.
func rowCount(t *testing.T, dbURL, table string) int {
	t.Helper()
	var n int
	if err := openPool(t, dbURL).QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestTokensAreStoredHashed checks that an access token, a refresh token and a code are each stored, and that
// none of them appears in Postgres as given.
func TestTokensAreStoredHashed(t *testing.T) {
	ctx := context.Background()
	dbURL := testDatabase(t)
	s := NewStore(openPool(t, dbURL))
	grantID := addGrant(t, s, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com"})
	access, refresh, err := s.IssueTokens(ctx, grantID, t0)
	if err != nil {
		t.Fatalf("IssueTokens: %v", err)
	}
	code, err := s.AddCode(ctx, grantID, "the-challenge", claudeRedirectURI, t0)
	if err != nil {
		t.Fatalf("AddCode: %v", err)
	}
	for table, raw := range map[string]string{
		"sign_in_access_tokens": access, "sign_in_refresh_tokens": refresh, "sign_in_codes": code,
	} {
		if n := rowCount(t, dbURL, table); n != 1 {
			t.Errorf("%s has %d rows, want the one just given out", table, n)
		}
		if rawStored(t, dbURL, table, raw) {
			t.Errorf("%s: stored as given, want only its hash", table)
		}
	}
}

// withCode returns a store with one grant, its ID, and a fresh authorization code for it issued at t0.
func withCode(t *testing.T) (s *Store, grantID, raw string) {
	t.Helper()
	s = testStore(t)
	grantID = addGrant(t, s, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com"})
	raw, err := s.AddCode(context.Background(), grantID, testChallenge, claudeRedirectURI, t0)
	if err != nil || raw == "" {
		t.Fatalf("AddCode = %q, %v; want a code", raw, err)
	}
	return s, grantID, raw
}

// TestUnknownCodeIsRefused checks that a code never given out is refused, without an error.
func TestUnknownCodeIsRefused(t *testing.T) {
	s, _, _ := withCode(t)
	if c, ok, err := s.TakeCode(context.Background(), "not-a-code", t0); ok || err != nil {
		t.Errorf("TakeCode = %+v, %v, %v; want refused, nil", c, ok, err)
	}
}

// TestGrantLookup checks that Grant finds a stored grant, and nothing for a deleted or unknown one.
func TestGrantLookup(t *testing.T) {
	s, grantID, _, _ := signedIn(t)
	ctx := context.Background()
	if g, ok, err := s.Grant(ctx, grantID); err != nil || !ok || g.Email != "test.ada@kthais.com" {
		t.Errorf("Grant = %+v, %v, %v; want ada's grant, true, nil", g, ok, err)
	}
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if _, ok, err := s.Grant(ctx, grantID); ok || err != nil {
		t.Errorf("Grant after delete = %v, %v; want gone, nil", ok, err)
	}
	if _, ok, err := s.Grant(ctx, "no-such-grant"); ok || err != nil {
		t.Errorf("Grant for an unknown ID = %v, %v; want gone, nil", ok, err)
	}
}

// spentByOneReplica presents the same raw token 20 times at once, alternately to two stores on dbURL, with take,
// and returns how many times it was accepted.
func spentByOneReplica(t *testing.T, dbURL, raw string, take func(s *Store, raw string) (bool, error)) int {
	t.Helper()
	first, second := NewStore(openPool(t, dbURL)), NewStore(openPool(t, dbURL))
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := range 20 {
		s := []*Store{first, second}[i%2]
		wg.Go(func() {
			ok, err := take(s, raw)
			if err != nil {
				t.Errorf("take: %v", err)
			}
			if ok {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return accepted
}

// TestRefreshTokenSpentOnceAcrossReplicas checks that one refresh token presented to two replicas at once is
// accepted by exactly one.
func TestRefreshTokenSpentOnceAcrossReplicas(t *testing.T) {
	dbURL := testDatabase(t)
	s := NewStore(openPool(t, dbURL))
	_, refresh, err := s.IssueTokens(context.Background(),
		addGrant(t, s, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"}), t0)
	if err != nil {
		t.Fatalf("IssueTokens: %v", err)
	}

	accepted := spentByOneReplica(t, dbURL, refresh, func(s *Store, raw string) (bool, error) {
		_, ok, err := s.TakeRefresh(context.Background(), raw, t0)
		return ok, err
	})
	if accepted != 1 {
		t.Errorf("TakeRefresh accepted the same token %d times, want exactly once", accepted)
	}
}

// TestCodeSpentOnceAcrossReplicas checks that one code presented to two replicas at once is accepted by exactly
// one.
func TestCodeSpentOnceAcrossReplicas(t *testing.T) {
	dbURL := testDatabase(t)
	s := NewStore(openPool(t, dbURL))
	raw, err := s.AddCode(context.Background(),
		addGrant(t, s, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"}),
		testChallenge, claudeRedirectURI, t0)
	if err != nil {
		t.Fatalf("AddCode: %v", err)
	}

	accepted := spentByOneReplica(t, dbURL, raw, func(s *Store, raw string) (bool, error) {
		_, ok, err := s.TakeCode(context.Background(), raw, t0)
		return ok, err
	})
	if accepted != 1 {
		t.Errorf("TakeCode accepted the same code %d times, want exactly once", accepted)
	}
}

// expiring is one kind of thing the store gives out that expires: give makes one at t0 on s, and take presents
// it at now, reporting whether it was accepted.
type expiring struct {
	name     string
	lifetime time.Duration
	give     func(t *testing.T, s *Store) string
	take     func(s *Store, raw string, now time.Time) (bool, error)
}

// expiringKinds covers the access token, the refresh token, the code and the sign-in in progress.
func expiringKinds() []expiring {
	ctx := context.Background()
	grant := func(t *testing.T, s *Store) string {
		t.Helper()
		return addGrant(t, s, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"})
	}
	tokens := func(t *testing.T, s *Store) (access, refresh string) {
		t.Helper()
		access, refresh, err := s.IssueTokens(ctx, grant(t, s), t0)
		if err != nil {
			t.Fatalf("IssueTokens: %v", err)
		}
		return access, refresh
	}
	return []expiring{
		{"access token", accessLifetime,
			func(t *testing.T, s *Store) string { access, _ := tokens(t, s); return access },
			func(s *Store, raw string, now time.Time) (bool, error) {
				_, ok, err := s.LookupAccess(ctx, raw, now)
				return ok, err
			}},
		{"refresh token", refreshLifetime,
			func(t *testing.T, s *Store) string { _, refresh := tokens(t, s); return refresh },
			func(s *Store, raw string, now time.Time) (bool, error) {
				_, ok, err := s.TakeRefresh(ctx, raw, now)
				return ok, err
			}},
		{"code", codeLifetime,
			func(t *testing.T, s *Store) string {
				t.Helper()
				raw, err := s.AddCode(ctx, grant(t, s), testChallenge, claudeRedirectURI, t0)
				if err != nil {
					t.Fatalf("AddCode: %v", err)
				}
				return raw
			},
			func(s *Store, raw string, now time.Time) (bool, error) {
				_, ok, err := s.TakeCode(ctx, raw, now)
				return ok, err
			}},
		{"sign-in in progress", pendingLifetime,
			func(t *testing.T, s *Store) string {
				t.Helper()
				state, err := s.AddPending(ctx, pending{claudeState: "claude-state", challenge: testChallenge, redirectURI: claudeRedirectURI}, t0)
				if err != nil {
					t.Fatalf("AddPending: %v", err)
				}
				return state
			},
			func(s *Store, raw string, now time.Time) (bool, error) {
				_, ok, err := s.TakePending(ctx, raw, now)
				return ok, err
			}},
	}
}

// TestExpiredIsRefused checks that an expired access token, refresh token, code or sign-in in progress is
// refused, by the store that gave it out and by a new one after a restart.
func TestExpiredIsRefused(t *testing.T) {
	for _, kind := range expiringKinds() {
		for _, restart := range []bool{false, true} {
			name := kind.name + ", same process"
			if restart {
				name = kind.name + ", after a restart"
			}
			t.Run(name, func(t *testing.T) {
				dbURL := testDatabase(t)
				s := NewStore(openPool(t, dbURL))
				raw := kind.give(t, s)
				if restart {
					s = NewStore(openPool(t, dbURL))
				}
				ok, err := kind.take(s, raw, t0.Add(kind.lifetime+time.Second))
				if err != nil || ok {
					t.Errorf("presented after it expired: ok %v, err %v; want refused, nil", ok, err)
				}
			})
		}
	}
}

// TestUnexpiredIsAccepted checks that an access token, refresh token, code or sign-in in progress is still
// accepted just before it expires, after a restart.
func TestUnexpiredIsAccepted(t *testing.T) {
	for _, kind := range expiringKinds() {
		t.Run(kind.name, func(t *testing.T) {
			dbURL := testDatabase(t)
			raw := kind.give(t, NewStore(openPool(t, dbURL)))
			ok, err := kind.take(NewStore(openPool(t, dbURL)), raw, t0.Add(kind.lifetime-time.Second))
			if err != nil || !ok {
				t.Errorf("presented just before it expires: ok %v, err %v; want accepted, nil", ok, err)
			}
		})
	}
}

// deletedGrant returns a store with a grant for cy that has already been deleted, and its ID.
func deletedGrant(t *testing.T) (s *Store, grantID string) {
	t.Helper()
	s = testStore(t)
	grantID = addGrant(t, s, Grant{Subject: "fake-cy", Email: "test.cy@kthais.com", RefreshToken: "is-refresh"})
	if err := s.DeleteGrant(context.Background(), grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	return s, grantID
}

// TestDeletedGrantEndsItsCodes checks that a code given out for a grant is refused once the grant ends.
func TestDeletedGrantEndsItsCodes(t *testing.T) {
	ctx := context.Background()
	s, grantID, raw := withCode(t)
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if _, ok, err := s.TakeCode(ctx, raw, t0); ok || err != nil {
		t.Errorf("TakeCode after the grant ended: ok %v, err %v; want refused, nil", ok, err)
	}
}

// TestDeleteGrantTwiceIsFine checks that deleting a grant that is already gone returns nil.
func TestDeleteGrantTwiceIsFine(t *testing.T) {
	s, grantID := deletedGrant(t)
	if err := s.DeleteGrant(context.Background(), grantID); err != nil {
		t.Errorf("second DeleteGrant: %v, want nil", err)
	}
}

// TestIssueTokensForAnEndedGrant checks that IssueTokens refuses a deleted grant with errNoGrant.
func TestIssueTokensForAnEndedGrant(t *testing.T) {
	s, grantID := deletedGrant(t)
	if _, _, err := s.IssueTokens(context.Background(), grantID, t0); !errors.Is(err, errNoGrant) {
		t.Errorf("IssueTokens for a deleted grant: err %v, want errNoGrant", err)
	}
}

// TestSetIdentityRefreshOnAnEndedGrant checks that SetIdentityRefresh on a deleted grant returns nil and brings
// nothing back.
func TestSetIdentityRefreshOnAnEndedGrant(t *testing.T) {
	ctx := context.Background()
	s, grantID := deletedGrant(t)
	if err := s.SetIdentityRefresh(ctx, grantID, "new-is-refresh"); err != nil {
		t.Errorf("SetIdentityRefresh on a deleted grant: %v, want nil", err)
	}
	if _, ok, err := s.Grant(ctx, grantID); ok || err != nil {
		t.Errorf("Grant after SetIdentityRefresh on a deleted grant: ok %v, err %v; want gone, nil", ok, err)
	}
}

// TestSetIdentityRefreshKeepsTheNewToken checks that the grant keeps the identity-service refresh token it was
// last given, for the next refresh.
func TestSetIdentityRefreshKeepsTheNewToken(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	grantID := addGrant(t, s, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh-1"})
	if err := s.SetIdentityRefresh(ctx, grantID, "is-refresh-2"); err != nil {
		t.Fatalf("SetIdentityRefresh: %v", err)
	}
	if g, ok, err := s.Grant(ctx, grantID); err != nil || !ok || g.RefreshToken != "is-refresh-2" {
		t.Errorf("Grant = %+v, %v, %v; want RefreshToken is-refresh-2", g, ok, err)
	}
}

// TestStoreErrorsWithPostgresDown checks that each store method returns an error, not a refusal, when Postgres
// fails.
func TestStoreErrorsWithPostgresDown(t *testing.T) {
	ctx := context.Background()
	s := NewStore(closedPool(t, testDatabase(t)))
	calls := map[string]func() error{
		"AddGrant": func() error { _, err := s.AddGrant(ctx, Grant{Email: "test.ada@kthais.com"}); return err },
		"IssueTokens": func() error {
			_, _, err := s.IssueTokens(ctx, "grant", t0)
			if errors.Is(err, errNoGrant) {
				return nil // a refusal, which Postgres being down must never look like
			}
			return err
		},
		"LookupAccess":       func() error { _, _, err := s.LookupAccess(ctx, "token", t0); return err },
		"TakeRefresh":        func() error { _, _, err := s.TakeRefresh(ctx, "token", t0); return err },
		"PeekRefresh":        func() error { _, _, _, err := s.PeekRefresh(ctx, "token", t0); return err },
		"SetIdentityRefresh": func() error { return s.SetIdentityRefresh(ctx, "grant", "token") },
		"Grant":              func() error { _, _, err := s.Grant(ctx, "grant"); return err },
		"DeleteGrant":        func() error { return s.DeleteGrant(ctx, "grant") },
		"AddCode":            func() error { _, err := s.AddCode(ctx, "grant", "c", "r", t0); return err },
		"TakeCode":           func() error { _, _, err := s.TakeCode(ctx, "code", t0); return err },
		"AddPending":         func() error { _, err := s.AddPending(ctx, pending{}, t0); return err },
		"TakePending":        func() error { _, _, err := s.TakePending(ctx, "state", t0); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(); err == nil {
				t.Errorf("%s with Postgres down returned no error", name)
			}
		})
	}
}
