//go:build stale17

// Left out of the build on the 17-postgres-sign-ins branch: written against the in-memory store and the old
// signatures. refactor-ticket reconciles it with the acceptance tests, then drops this tag.

package signin

import (
	"sync"
	"testing"
	"time"
)

// t0 is a fixed "now" so tests can move time forward without waiting.
var t0 = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

// signedIn returns a store with one grant, its ID, and a fresh pair of tokens issued at t0.
func signedIn(t *testing.T) (s *Store, grantID, access, refresh string) {
	t.Helper()
	s = NewStore()
	grantID = s.AddGrant(Grant{Subject: "is-user-1", Email: "ada@example.com", RefreshToken: "is-refresh"})
	if grantID == "" {
		t.Fatal("AddGrant returned an empty ID")
	}
	access, refresh, err := s.IssueTokens(grantID, t0)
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
	got, ok := s.LookupAccess(access, t0.Add(time.Minute))
	if !ok || got != grantID {
		t.Errorf("LookupAccess = %q, %v; want %q, true", got, ok, grantID)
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
			if got, ok := s.LookupAccess(tt.token, tt.now); ok {
				t.Errorf("LookupAccess accepted it, grant %q", got)
			}
		})
	}
}

// TestRefreshTokenWorksOnce checks that a refresh token finds its grant once, then never again.
func TestRefreshTokenWorksOnce(t *testing.T) {
	s, grantID, _, refresh := signedIn(t)
	if got, ok := s.TakeRefresh(refresh, t0.Add(time.Hour)); !ok || got != grantID {
		t.Fatalf("first TakeRefresh = %q, %v; want %q, true", got, ok, grantID)
	}
	if _, ok := s.TakeRefresh(refresh, t0.Add(time.Hour)); ok {
		t.Error("second TakeRefresh accepted the same token")
	}
}

// TestRefreshTokenExpires checks that a refresh token stops working after refreshLifetime.
func TestRefreshTokenExpires(t *testing.T) {
	s, _, _, refresh := signedIn(t)
	if _, ok := s.TakeRefresh(refresh, t0.Add(refreshLifetime+time.Second)); ok {
		t.Error("TakeRefresh accepted an expired token")
	}
}

// TestDeleteGrantEndsItsTokens checks that deleting a grant makes both its tokens useless.
func TestDeleteGrantEndsItsTokens(t *testing.T) {
	s, grantID, access, refresh := signedIn(t)
	s.DeleteGrant(grantID)
	if _, ok := s.LookupAccess(access, t0); ok {
		t.Error("LookupAccess accepted a token of a deleted grant")
	}
	if _, ok := s.TakeRefresh(refresh, t0); ok {
		t.Error("TakeRefresh accepted a token of a deleted grant")
	}
}

// TestIssueTokensNeedsAGrant checks that tokens can't be issued for a grant that doesn't exist.
func TestIssueTokensNeedsAGrant(t *testing.T) {
	if _, _, err := NewStore().IssueTokens("no-such-grant", t0); err != errNoGrant {
		t.Errorf("err = %v, want errNoGrant", err)
	}
}

// TestTokensAreStoredHashed checks that the raw tokens never appear as keys in the store.
func TestTokensAreStoredHashed(t *testing.T) {
	s, _, access, refresh := signedIn(t)
	if _, raw := s.access[access]; raw {
		t.Error("access token stored as given, want only its hash")
	}
	if _, raw := s.refresh[refresh]; raw {
		t.Error("refresh token stored as given, want only its hash")
	}
	if _, hashed := s.access[hashToken(access)]; !hashed {
		t.Error("access token not stored under its hash")
	}
}

// TestStoreIsSafeForConcurrentUse runs many sign-ins at once. Without the mutex, `go test -race`
// (which `make test` uses) reports a data race here, or the runtime crashes on a concurrent map write.
func TestStoreIsSafeForConcurrentUse(t *testing.T) {
	s := NewStore()
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := s.AddGrant(Grant{Subject: "is-user", Email: "ada@example.com"})
			access, refresh, err := s.IssueTokens(id, t0)
			if err != nil {
				t.Errorf("IssueTokens: %v", err)
				return
			}
			s.LookupAccess(access, t0)
			s.TakeRefresh(refresh, t0)
			s.DeleteGrant(id)
		}()
	}
	wg.Wait()
}

// withCode returns a store with one grant, its ID, and a fresh authorization code for it issued at t0.
func withCode(t *testing.T) (s *Store, grantID, raw string) {
	t.Helper()
	s = NewStore()
	grantID = s.AddGrant(Grant{Subject: "is-user-1", Email: "ada@example.com"})
	raw = s.AddCode(grantID, "the-challenge", "https://claude.ai/api/mcp/auth_callback", t0)
	if raw == "" {
		t.Fatal("AddCode returned an empty code")
	}
	return s, grantID, raw
}

// TestCodeWorksOnce checks that a code gives back everything it was issued with, once, then never again.
func TestCodeWorksOnce(t *testing.T) {
	s, grantID, raw := withCode(t)
	c, ok := s.TakeCode(raw, t0.Add(10*time.Second))
	if !ok {
		t.Fatal("first TakeCode refused a fresh code")
	}
	if c.grantID != grantID || c.challenge != "the-challenge" || c.redirectURI != "https://claude.ai/api/mcp/auth_callback" {
		t.Errorf("TakeCode = %+v, want grant %q, the challenge and the redirect URI it was issued with", c, grantID)
	}
	if _, ok := s.TakeCode(raw, t0.Add(10*time.Second)); ok {
		t.Error("second TakeCode accepted the same code")
	}
}

// TestCodeRejections checks every way a code must fail.
func TestCodeRejections(t *testing.T) {
	tests := []struct {
		name  string
		setup func(s *Store, grantID string)
		code  func(raw string) string
		now   time.Time
	}{
		{"unknown", nil, func(string) string { return "not-a-code" }, t0},
		{"expired", nil, func(raw string) string { return raw }, t0.Add(codeLifetime + time.Second)},
		{"grant deleted", func(s *Store, id string) { s.DeleteGrant(id) }, func(raw string) string { return raw }, t0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, grantID, raw := withCode(t)
			if tt.setup != nil {
				tt.setup(s, grantID)
			}
			if c, ok := s.TakeCode(tt.code(raw), tt.now); ok {
				t.Errorf("TakeCode accepted it: %+v", c)
			}
		})
	}
}

// TestCodesAreStoredHashed checks that the raw code never appears as a key in the store.
func TestCodesAreStoredHashed(t *testing.T) {
	s, _, raw := withCode(t)
	if _, stored := s.codes[raw]; stored {
		t.Error("code stored as given, want only its hash")
	}
	if _, stored := s.codes[hashToken(raw)]; !stored {
		t.Error("code not stored under its hash")
	}
}

// TestCodesAreSafeForConcurrentUse trades many codes at once; `go test -race` reports a missing lock.
func TestCodesAreSafeForConcurrentUse(t *testing.T) {
	s := NewStore()
	id := s.AddGrant(Grant{Subject: "is-user", Email: "ada@example.com"})
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.TakeCode(s.AddCode(id, "c", "r", t0), t0)
		}()
	}
	wg.Wait()
}

// TestGrantLookup checks that Grant finds a stored grant, and nothing for a deleted or unknown one.
func TestGrantLookup(t *testing.T) {
	s, grantID, _, _ := signedIn(t)
	if g, ok := s.Grant(grantID); !ok || g.Email != "ada@example.com" {
		t.Errorf("Grant = %+v, %v; want ada's grant, true", g, ok)
	}
	s.DeleteGrant(grantID)
	if _, ok := s.Grant(grantID); ok {
		t.Error("Grant found a deleted grant")
	}
	if _, ok := s.Grant("no-such-grant"); ok {
		t.Error("Grant found an unknown grant")
	}
}
