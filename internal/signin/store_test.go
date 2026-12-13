package signin

import (
	"context"
	"testing"
	"time"
)

// t0 is a fixed "now" so tests can move time forward without waiting.
var t0 = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

// testStore returns a store on a new, migrated database. The test is skipped without TEST_DATABASE_URL.
func testStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(accOpen(t, accDatabase(t)))
}

// signedIn returns a store with one grant, its ID, and a fresh pair of tokens issued at t0.
func signedIn(t *testing.T) (s *Store, grantID, access, refresh string) {
	t.Helper()
	ctx := context.Background()
	s = testStore(t)
	grantID, err := s.AddGrant(ctx, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"})
	if err != nil || grantID == "" {
		t.Fatalf("AddGrant = %q, %v; want an ID", grantID, err)
	}
	access, refresh, err = s.IssueTokens(ctx, grantID, t0)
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

// TestAccessTokenRejections checks every way an access token must fail.
func TestAccessTokenRejections(t *testing.T) {
	s, _, access, refresh := signedIn(t)
	tests := []struct {
		name  string
		token string
		now   time.Time
	}{
		{"unknown", "not-a-token", t0},
		{"expired", access, t0.Add(accessLifetime + time.Second)},
		{"refresh token used as access", refresh, t0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok, err := s.LookupAccess(context.Background(), tt.token, tt.now); ok || err != nil {
				t.Errorf("LookupAccess = %q, %v, %v; want refused, nil", got, ok, err)
			}
		})
	}
}

// rawStored reports whether raw appears anywhere in a row of table, in the database at dbURL.
func rawStored(t *testing.T, dbURL, table, raw string) bool {
	t.Helper()
	var found bool
	err := accOpen(t, dbURL).QueryRow(context.Background(),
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
	if err := accOpen(t, dbURL).QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestTokensAreStoredHashed checks that an access token, a refresh token and a code are each stored, and that
// none of them appears in Postgres as given.
func TestTokensAreStoredHashed(t *testing.T) {
	ctx := context.Background()
	dbURL := accDatabase(t)
	s := NewStore(accOpen(t, dbURL))
	grantID, err := s.AddGrant(ctx, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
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
	ctx := context.Background()
	s = testStore(t)
	grantID, err := s.AddGrant(ctx, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	raw, err = s.AddCode(ctx, grantID, "the-challenge", "https://claude.ai/api/mcp/auth_callback", t0)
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
