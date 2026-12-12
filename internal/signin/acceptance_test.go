package signin

// Acceptance tests for #17: sign-ins kept in Postgres, and the fake's AIS-style test people. A restart is a new
// Service or Store on a new pool to the same database; Postgres being down is a Service or Store on a closed
// pool. Every test needs TEST_DATABASE_URL and is skipped without it.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/kthaisociety/agneta/internal/db"
	"github.com/kthaisociety/agneta/internal/db/dbtest"
)

const (
	accURL    = "https://agneta.example.com"
	accDomain = "kthais.com" // the default AUTH_ALLOWED_EMAIL_DOMAIN, which the fake's people are made for
)

// accT0 is a fixed "now" for the store tests, so they can move time forward without waiting.
var accT0 = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

// accDatabase creates a new, migrated database and returns its URL. The test is skipped without TEST_DATABASE_URL.
func accDatabase(t *testing.T) string {
	t.Helper()
	dbURL := dbtest.EmptyDatabase(t)
	pool := accOpen(t, dbURL)
	if err := db.Migrate(context.Background(), pool, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	pool.Close()
	return dbURL
}

// accOpen opens a pool to dbURL: one agneta process, or one replica. It's closed when the test ends.
func accOpen(t *testing.T, dbURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// accDown returns a pool to dbURL that is already closed: Postgres as unreachable as it gets.
func accDown(t *testing.T, dbURL string) *pgxpool.Pool {
	t.Helper()
	pool := accOpen(t, dbURL)
	pool.Close()
	return pool
}

// accService starts agneta's sign-in with the fake on dbURL, as a fresh process would.
func accService(t *testing.T, dbURL string) *Service {
	t.Helper()
	return New(accURL, accOpen(t, dbURL), Fake{}, accDomain)
}

// accRoutes is sv's routes plus the fake sign-in page, and /mcp answering with the caller's grant ID.
func accRoutes(sv *Service) http.Handler {
	mux := http.NewServeMux()
	Fake{}.Register(mux)
	sv.Register(mux)
	mux.Handle("/mcp", sv.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, auth.TokenInfoFromContext(r.Context()).UserID)
	})))
	return mux
}

// accGet sends GET path to sv, as a browser would, without following redirects.
func accGet(sv *Service, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	accRoutes(sv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// accAuthorize sends the browser to /oauth/authorize as Claude does and returns the state agneta passed to the
// fake identity-service.
func accAuthorize(t *testing.T, sv *Service) string {
	t.Helper()
	rec := accGet(sv, "/oauth/authorize?"+url.Values{
		"response_type":         {"code"},
		"client_id":             {claudeClientID},
		"redirect_uri":          {claudeRedirectURI},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {"claude-state"},
		"resource":              {accURL + "/mcp"},
	}.Encode())
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize: status %d, want 302 (body %q)", rec.Code, rec.Body.String())
	}
	to, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || to.Query().Get("state") == "" {
		t.Fatalf("authorize redirected to %q, want the fake sign-in page with a state", rec.Header().Get("Location"))
	}
	return to.Query().Get("state")
}

// accCallback is the browser coming back from the fake sign-in page as the person key, with state.
func accCallback(sv *Service, key, state string) *httptest.ResponseRecorder {
	return accGet(sv, "/auth/callback?"+url.Values{"code": {fakeCodePrefix + key}, "state": {state}}.Encode())
}

// accCodeFrom returns the code in a callback's redirect back to Claude, failing unless there is one.
func accCodeFrom(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	back, err := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || err != nil || back.Query().Get("code") == "" {
		t.Fatalf("callback: status %d, Location %q; want a 302 to Claude with a code (body %q)",
			rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	return back.Query().Get("code")
}

// accCode signs the person key in on sv and returns the code Claude gets.
func accCode(t *testing.T, sv *Service, key string) string {
	t.Helper()
	return accCodeFrom(t, accCallback(sv, key, accAuthorize(t, sv)))
}

// accAnswer is the token endpoint's answer: its status and its JSON body, if any.
type accAnswer struct {
	status int
	body   map[string]any
}

// accPostToken sends form to POST /oauth/token as Claude's server does, and decodes the JSON answer if any.
func accPostToken(sv *Service, form url.Values) accAnswer {
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	accRoutes(sv).ServeHTTP(rec, req)
	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	return accAnswer{rec.Code, body}
}

// accTrade is the form Claude sends to trade a code for tokens.
func accTrade(code string) url.Values {
	return url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {claudeClientID},
		"code":          {code},
		"redirect_uri":  {claudeRedirectURI},
		"code_verifier": {testVerifier},
	}
}

// accRefresh is the form Claude sends to refresh.
func accRefresh(refresh string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "client_id": {claudeClientID}, "refresh_token": {refresh}}
}

// accTokensFrom returns the access and refresh token in a 200 token answer, failing on anything else.
func accTokensFrom(t *testing.T, a accAnswer) (access, refresh string) {
	t.Helper()
	access, _ = a.body["access_token"].(string)
	refresh, _ = a.body["refresh_token"].(string)
	if a.status != http.StatusOK || access == "" || refresh == "" {
		t.Fatalf("token answer: status %d, %v; want 200 with an access and a refresh token", a.status, a.body)
	}
	return access, refresh
}

// accTokens signs the person key in on sv and trades the code, returning the access and refresh token.
func accTokens(t *testing.T, sv *Service, key string) (access, refresh string) {
	t.Helper()
	return accTokensFrom(t, accPostToken(sv, accTrade(accCode(t, sv, key))))
}

// accMCP calls /mcp on sv with access as the bearer token.
func accMCP(sv *Service, access string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+access)
	rec := httptest.NewRecorder()
	accRoutes(sv).ServeHTTP(rec, req)
	return rec
}

// accGrantOf returns the grant ID behind access on sv, failing unless /mcp lets it through.
func accGrantOf(t *testing.T, sv *Service, access string) string {
	t.Helper()
	rec := accMCP(sv, access)
	if rec.Code != http.StatusOK || rec.Body.String() == "" {
		t.Fatalf("/mcp with the access token: status %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// accIsServerError fails the test unless status is a 5xx.
func accIsServerError(t *testing.T, what string, status int) {
	t.Helper()
	if status < 500 || status > 599 {
		t.Fatalf("%s with Postgres down: status %d, want a server error (5xx)", what, status)
	}
}

// --- Behaviour 1–6: the sign-in survives a restart at every step ---

// TestAcceptanceSignInInProgressSurvivesRestart checks that a sign-in started before a restart finishes after it.
func TestAcceptanceSignInInProgressSurvivesRestart(t *testing.T) {
	dbURL := accDatabase(t)
	state := accAuthorize(t, accService(t, dbURL))

	accCodeFrom(t, accCallback(accService(t, dbURL), "ada", state))
}

// TestAcceptanceCodeSurvivesRestart checks that a code handed to Claude before a restart is traded after it.
func TestAcceptanceCodeSurvivesRestart(t *testing.T) {
	dbURL := accDatabase(t)
	code := accCode(t, accService(t, dbURL), "ada")

	accTokensFrom(t, accPostToken(accService(t, dbURL), accTrade(code)))
}

// TestAcceptanceAccessTokenSurvivesRestart checks that /mcp accepts, after a restart, an access token given out
// before it.
func TestAcceptanceAccessTokenSurvivesRestart(t *testing.T) {
	dbURL := accDatabase(t)
	access, _ := accTokens(t, accService(t, dbURL), "ada")

	accGrantOf(t, accService(t, dbURL), access)
}

// TestAcceptanceRefreshSurvivesRestart checks that a refresh token given out before a restart gives, after it,
// a new access token that /mcp accepts.
func TestAcceptanceRefreshSurvivesRestart(t *testing.T) {
	dbURL := accDatabase(t)
	_, refresh := accTokens(t, accService(t, dbURL), "ada")
	after := accService(t, dbURL)

	access, _ := accTokensFrom(t, accPostToken(after, accRefresh(refresh)))
	accGrantOf(t, after, access)
}

// TestAcceptanceAuthorSurvivesRestart checks that, after a restart, Author still finds who is behind a grant.
func TestAcceptanceAuthorSurvivesRestart(t *testing.T) {
	dbURL := accDatabase(t)
	access, _ := accTokens(t, accService(t, dbURL), "ada")
	after := accService(t, dbURL)

	g, ok, err := after.Author(context.Background(), accGrantOf(t, after, access))
	if err != nil || !ok || g.Email != "test.ada@kthais.com" {
		t.Errorf("Author = %+v, %v, %v; want test.ada@kthais.com, true, nil", g, ok, err)
	}
}

// --- Once only, also across a restart ---

// TestAcceptanceCodeWorksOnceAcrossRestart checks that a code traded before a restart is refused after it.
func TestAcceptanceCodeWorksOnceAcrossRestart(t *testing.T) {
	dbURL := accDatabase(t)
	before := accService(t, dbURL)
	code := accCode(t, before, "ada")
	accTokensFrom(t, accPostToken(before, accTrade(code)))

	a := accPostToken(accService(t, dbURL), accTrade(code))
	if a.status != http.StatusBadRequest || a.body["error"] != "invalid_grant" {
		t.Errorf("second trade: status %d, %v; want 400 invalid_grant", a.status, a.body)
	}
}

// TestAcceptanceRefreshTokenWorksOnceAcrossRestart checks that a refresh token spent before a restart is refused
// after it.
func TestAcceptanceRefreshTokenWorksOnceAcrossRestart(t *testing.T) {
	dbURL := accDatabase(t)
	before := accService(t, dbURL)
	_, refresh := accTokens(t, before, "ada")
	accTokensFrom(t, accPostToken(before, accRefresh(refresh)))

	a := accPostToken(accService(t, dbURL), accRefresh(refresh))
	if a.status != http.StatusBadRequest || a.body["error"] != "invalid_grant" {
		t.Errorf("second refresh: status %d, %v; want 400 invalid_grant", a.status, a.body)
	}
}

// TestAcceptanceSignInFinishesOnceAcrossRestart checks that a sign-in state used before a restart is refused
// after it.
func TestAcceptanceSignInFinishesOnceAcrossRestart(t *testing.T) {
	dbURL := accDatabase(t)
	before := accService(t, dbURL)
	state := accAuthorize(t, before)
	accCodeFrom(t, accCallback(before, "ada", state))

	if rec := accCallback(accService(t, dbURL), "ada", state); rec.Code != http.StatusBadRequest {
		t.Errorf("second callback: status %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}
}

// TestAcceptanceRefreshTokenSpentOnceAcrossReplicas checks that one refresh token presented to two replicas at
// once is accepted by exactly one.
func TestAcceptanceRefreshTokenSpentOnceAcrossReplicas(t *testing.T) {
	dbURL := accDatabase(t)
	ctx := context.Background()
	first, second := NewStore(accOpen(t, dbURL)), NewStore(accOpen(t, dbURL))
	grantID, err := first.AddGrant(ctx, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	_, refresh, err := first.IssueTokens(ctx, grantID, accT0)
	if err != nil {
		t.Fatalf("IssueTokens: %v", err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := range 20 {
		s := []*Store{first, second}[i%2]
		wg.Go(func() {
			_, ok, err := s.TakeRefresh(ctx, refresh, accT0)
			if err != nil {
				t.Errorf("TakeRefresh: %v", err)
			}
			if ok {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if accepted != 1 {
		t.Errorf("TakeRefresh accepted the same token %d times, want exactly once", accepted)
	}
}

// TestAcceptanceCodeSpentOnceAcrossReplicas checks that one code presented to two replicas at once is accepted
// by exactly one.
func TestAcceptanceCodeSpentOnceAcrossReplicas(t *testing.T) {
	dbURL := accDatabase(t)
	ctx := context.Background()
	first, second := NewStore(accOpen(t, dbURL)), NewStore(accOpen(t, dbURL))
	grantID, err := first.AddGrant(ctx, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	raw, err := first.AddCode(ctx, grantID, testChallenge, claudeRedirectURI, accT0)
	if err != nil {
		t.Fatalf("AddCode: %v", err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := range 20 {
		s := []*Store{first, second}[i%2]
		wg.Go(func() {
			_, ok, err := s.TakeCode(ctx, raw, accT0)
			if err != nil {
				t.Errorf("TakeCode: %v", err)
			}
			if ok {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if accepted != 1 {
		t.Errorf("TakeCode accepted the same code %d times, want exactly once", accepted)
	}
}

// --- Expiry, before and after a restart ---

// accExpiring is one kind of thing the store gives out that expires: give makes one at accT0 on s, and take
// presents it at now, reporting whether it was accepted.
type accExpiring struct {
	name     string
	lifetime time.Duration
	give     func(t *testing.T, s *Store) string
	take     func(s *Store, raw string, now time.Time) (bool, error)
}

// accExpiringKinds covers the access token, the refresh token, the code and the sign-in in progress.
func accExpiringKinds() []accExpiring {
	ctx := context.Background()
	grant := func(t *testing.T, s *Store) string {
		t.Helper()
		grantID, err := s.AddGrant(ctx, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh"})
		if err != nil {
			t.Fatalf("AddGrant: %v", err)
		}
		return grantID
	}
	tokens := func(t *testing.T, s *Store) (access, refresh string) {
		t.Helper()
		access, refresh, err := s.IssueTokens(ctx, grant(t, s), accT0)
		if err != nil {
			t.Fatalf("IssueTokens: %v", err)
		}
		return access, refresh
	}
	return []accExpiring{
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
				raw, err := s.AddCode(ctx, grant(t, s), testChallenge, claudeRedirectURI, accT0)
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
				state, err := s.AddPending(ctx, pending{claudeState: "claude-state", challenge: testChallenge, redirectURI: claudeRedirectURI}, accT0)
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

// TestAcceptanceExpiredIsRefused checks that an expired access token, refresh token, code or sign-in in progress
// is refused, by the store that gave it out and by a new one after a restart.
func TestAcceptanceExpiredIsRefused(t *testing.T) {
	for _, kind := range accExpiringKinds() {
		for _, restart := range []bool{false, true} {
			name := kind.name + ", same process"
			if restart {
				name = kind.name + ", after a restart"
			}
			t.Run(name, func(t *testing.T) {
				dbURL := accDatabase(t)
				s := NewStore(accOpen(t, dbURL))
				raw := kind.give(t, s)
				if restart {
					s = NewStore(accOpen(t, dbURL))
				}
				ok, err := kind.take(s, raw, accT0.Add(kind.lifetime+time.Second))
				if err != nil || ok {
					t.Errorf("presented after it expired: ok %v, err %v; want refused, nil", ok, err)
				}
			})
		}
	}
}

// TestAcceptanceUnexpiredIsAccepted checks that an access token, refresh token, code or sign-in in progress is
// still accepted just before it expires, after a restart.
func TestAcceptanceUnexpiredIsAccepted(t *testing.T) {
	for _, kind := range accExpiringKinds() {
		t.Run(kind.name, func(t *testing.T) {
			dbURL := accDatabase(t)
			raw := kind.give(t, NewStore(accOpen(t, dbURL)))
			ok, err := kind.take(NewStore(accOpen(t, dbURL)), raw, accT0.Add(kind.lifetime-time.Second))
			if err != nil || !ok {
				t.Errorf("presented just before it expires: ok %v, err %v; want accepted, nil", ok, err)
			}
		})
	}
}

// --- The fake's people ---

// TestAcceptanceFakeOffersTheTestPeople checks that the fake sign-in page offers the three AIS-style people.
func TestAcceptanceFakeOffersTheTestPeople(t *testing.T) {
	mux := http.NewServeMux()
	Fake{}.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Fake{}.SignInURL("s"), nil))
	for _, email := range []string{"test.ada@kthais.com", "test.bo@kthais.example", "test.cy@kthais.com"} {
		if !strings.Contains(rec.Body.String(), email) {
			t.Errorf("the fake sign-in page doesn't offer %s:\n%s", email, rec.Body.String())
		}
	}
}

// TestAcceptanceOutsideDomainIsRefused checks that test.bo@kthais.example is refused at sign-in with the
// reconnect page and no code.
func TestAcceptanceOutsideDomainIsRefused(t *testing.T) {
	sv := accService(t, accDatabase(t))
	rec := accCallback(sv, "bo", accAuthorize(t, sv))
	if rec.Code != http.StatusForbidden || rec.Header().Get("Location") != "" {
		t.Fatalf("callback for bo: status %d, Location %q; want 403 and no redirect", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(rec.Body.String(), "connect again") {
		t.Errorf("callback for bo: body %q, want the reconnect page", rec.Body.String())
	}
}

// --- Revocation ---

// accRevokedCy signs cy in on one replica and has the next refresh revoke them there. It returns the database,
// cy's grant ID, and the access and refresh token cy held.
func accRevokedCy(t *testing.T) (dbURL, grantID, access, refresh string) {
	t.Helper()
	dbURL = accDatabase(t)
	sv := accService(t, dbURL)
	access, refresh = accTokens(t, sv, "cy")
	grantID = accGrantOf(t, sv, access)
	a := accPostToken(sv, accRefresh(refresh))
	if a.status != http.StatusBadRequest || a.body["error"] != "invalid_grant" {
		t.Fatalf("refresh for cy: status %d, %v; want 400 invalid_grant", a.status, a.body)
	}
	return dbURL, grantID, access, refresh
}

// TestAcceptanceRevokedAccessTokenStopsWorking checks that once cy is revoked, their access token is refused,
// on every replica.
func TestAcceptanceRevokedAccessTokenStopsWorking(t *testing.T) {
	dbURL, _, access, _ := accRevokedCy(t)
	if rec := accMCP(accService(t, dbURL), access); rec.Code != http.StatusUnauthorized {
		t.Errorf("/mcp with cy's access token: status %d, want 401", rec.Code)
	}
}

// TestAcceptanceRevokedRefreshTokenStopsWorking checks that once cy is revoked, their refresh token is refused,
// on every replica.
func TestAcceptanceRevokedRefreshTokenStopsWorking(t *testing.T) {
	dbURL, _, _, refresh := accRevokedCy(t)
	a := accPostToken(accService(t, dbURL), accRefresh(refresh))
	if a.status != http.StatusBadRequest || a.body["error"] != "invalid_grant" {
		t.Errorf("refresh for cy again: status %d, %v; want 400 invalid_grant", a.status, a.body)
	}
}

// TestAcceptanceRevokedGrantHasNoAuthor checks that once cy is revoked, Author finds nobody behind their grant,
// without an error.
func TestAcceptanceRevokedGrantHasNoAuthor(t *testing.T) {
	dbURL, grantID, _, _ := accRevokedCy(t)
	if g, ok, err := accService(t, dbURL).Author(context.Background(), grantID); ok || err != nil {
		t.Errorf("Author = %+v, %v, %v; want nobody, false, nil", g, ok, err)
	}
}

// TestAcceptanceDeletedGrantEndsItsCodes checks that a code given out for a grant is refused once the grant ends.
func TestAcceptanceDeletedGrantEndsItsCodes(t *testing.T) {
	dbURL := accDatabase(t)
	ctx := context.Background()
	s := NewStore(accOpen(t, dbURL))
	grantID, err := s.AddGrant(ctx, Grant{Subject: "fake-cy", Email: "test.cy@kthais.com", RefreshToken: "is-refresh"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	raw, err := s.AddCode(ctx, grantID, testChallenge, claudeRedirectURI, accT0)
	if err != nil {
		t.Fatalf("AddCode: %v", err)
	}
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if _, ok, err := s.TakeCode(ctx, raw, accT0); ok || err != nil {
		t.Errorf("TakeCode after the grant ended: ok %v, err %v; want refused, nil", ok, err)
	}
}

// TestAcceptanceDeleteGrantTwiceIsFine checks that deleting a grant that is already gone returns nil.
func TestAcceptanceDeleteGrantTwiceIsFine(t *testing.T) {
	ctx := context.Background()
	s := NewStore(accOpen(t, accDatabase(t)))
	grantID, err := s.AddGrant(ctx, Grant{Subject: "fake-cy", Email: "test.cy@kthais.com", RefreshToken: "is-refresh"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("first DeleteGrant: %v", err)
	}
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Errorf("second DeleteGrant: %v, want nil", err)
	}
}

// TestAcceptanceIssueTokensForAnEndedGrant checks that IssueTokens refuses a deleted grant with errNoGrant.
func TestAcceptanceIssueTokensForAnEndedGrant(t *testing.T) {
	ctx := context.Background()
	s := NewStore(accOpen(t, accDatabase(t)))
	grantID, err := s.AddGrant(ctx, Grant{Subject: "fake-cy", Email: "test.cy@kthais.com", RefreshToken: "is-refresh"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if _, _, err := s.IssueTokens(ctx, grantID, accT0); !errors.Is(err, errNoGrant) {
		t.Errorf("IssueTokens for a deleted grant: err %v, want errNoGrant", err)
	}
}

// TestAcceptanceSetIdentityRefreshOnAnEndedGrant checks that SetIdentityRefresh on a deleted grant returns nil
// and brings nothing back.
func TestAcceptanceSetIdentityRefreshOnAnEndedGrant(t *testing.T) {
	ctx := context.Background()
	s := NewStore(accOpen(t, accDatabase(t)))
	grantID, err := s.AddGrant(ctx, Grant{Subject: "fake-cy", Email: "test.cy@kthais.com", RefreshToken: "is-refresh"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	if err := s.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if err := s.SetIdentityRefresh(ctx, grantID, "new-is-refresh"); err != nil {
		t.Errorf("SetIdentityRefresh on a deleted grant: %v, want nil", err)
	}
	if _, ok, err := s.Grant(ctx, grantID); ok || err != nil {
		t.Errorf("Grant after SetIdentityRefresh on a deleted grant: ok %v, err %v; want gone, nil", ok, err)
	}
}

// TestAcceptanceRefreshKeepsTheNewIdentityToken checks that a refresh stores the identity-service refresh token
// identity-service gave back, for the next refresh.
func TestAcceptanceRefreshKeepsTheNewIdentityToken(t *testing.T) {
	ctx := context.Background()
	s := NewStore(accOpen(t, accDatabase(t)))
	grantID, err := s.AddGrant(ctx, Grant{Subject: "fake-ada", Email: "test.ada@kthais.com", RefreshToken: "is-refresh-1"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	if err := s.SetIdentityRefresh(ctx, grantID, "is-refresh-2"); err != nil {
		t.Fatalf("SetIdentityRefresh: %v", err)
	}
	if g, ok, err := s.Grant(ctx, grantID); err != nil || !ok || g.RefreshToken != "is-refresh-2" {
		t.Errorf("Grant = %+v, %v, %v; want RefreshToken is-refresh-2", g, ok, err)
	}
}

// --- Postgres failing ---

// TestAcceptanceMCPWithPostgresDownIsAServerError checks that /mcp answers a server error, not 401, when
// Postgres can't check the token.
func TestAcceptanceMCPWithPostgresDownIsAServerError(t *testing.T) {
	dbURL := accDatabase(t)
	access, _ := accTokens(t, accService(t, dbURL), "ada")

	down := New(accURL, accDown(t, dbURL), Fake{}, accDomain)
	accIsServerError(t, "/mcp", accMCP(down, access).Code)
}

// TestAcceptanceRefreshWithPostgresDownIsAServerError checks that a refresh answers a server error when
// Postgres fails.
func TestAcceptanceRefreshWithPostgresDownIsAServerError(t *testing.T) {
	dbURL := accDatabase(t)
	_, refresh := accTokens(t, accService(t, dbURL), "ada")

	a := accPostToken(New(accURL, accDown(t, dbURL), Fake{}, accDomain), accRefresh(refresh))
	accIsServerError(t, "refresh", a.status)
}

// TestAcceptanceRefreshTokenSurvivesPostgresFailure checks that a refresh that failed on Postgres spent nothing:
// the same refresh token works once Postgres is back.
func TestAcceptanceRefreshTokenSurvivesPostgresFailure(t *testing.T) {
	dbURL := accDatabase(t)
	_, refresh := accTokens(t, accService(t, dbURL), "ada")
	accPostToken(New(accURL, accDown(t, dbURL), Fake{}, accDomain), accRefresh(refresh))

	accTokensFrom(t, accPostToken(accService(t, dbURL), accRefresh(refresh)))
}

// TestAcceptanceCodeTradeWithPostgresDownIsAServerError checks that trading a code answers a server error when
// Postgres fails.
func TestAcceptanceCodeTradeWithPostgresDownIsAServerError(t *testing.T) {
	dbURL := accDatabase(t)
	code := accCode(t, accService(t, dbURL), "ada")

	a := accPostToken(New(accURL, accDown(t, dbURL), Fake{}, accDomain), accTrade(code))
	accIsServerError(t, "code trade", a.status)
}

// TestAcceptanceCodeSurvivesPostgresFailure checks that a code trade that failed on Postgres spent nothing: the
// same code works once Postgres is back.
func TestAcceptanceCodeSurvivesPostgresFailure(t *testing.T) {
	dbURL := accDatabase(t)
	code := accCode(t, accService(t, dbURL), "ada")
	accPostToken(New(accURL, accDown(t, dbURL), Fake{}, accDomain), accTrade(code))

	accTokensFrom(t, accPostToken(accService(t, dbURL), accTrade(code)))
}

// TestAcceptanceAuthorizeWithPostgresDownIsAServerError checks that starting a sign-in answers a server error,
// not a redirect, when Postgres fails.
func TestAcceptanceAuthorizeWithPostgresDownIsAServerError(t *testing.T) {
	down := New(accURL, accDown(t, accDatabase(t)), Fake{}, accDomain)
	rec := accGet(down, "/oauth/authorize?"+url.Values{
		"response_type":         {"code"},
		"client_id":             {claudeClientID},
		"redirect_uri":          {claudeRedirectURI},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {"claude-state"},
	}.Encode())
	accIsServerError(t, "authorize", rec.Code)
}

// TestAcceptanceCallbackSurvivesPostgresFailure checks that a callback that failed on Postgres answers a server
// error and spends nothing: the same sign-in finishes once Postgres is back.
func TestAcceptanceCallbackSurvivesPostgresFailure(t *testing.T) {
	dbURL := accDatabase(t)
	state := accAuthorize(t, accService(t, dbURL))

	accIsServerError(t, "callback", accCallback(New(accURL, accDown(t, dbURL), Fake{}, accDomain), "ada", state).Code)
	accCodeFrom(t, accCallback(accService(t, dbURL), "ada", state))
}

// TestAcceptanceAuthorWithPostgresDownIsAnError checks that Author returns an error, not "grant ended", when
// Postgres fails.
func TestAcceptanceAuthorWithPostgresDownIsAnError(t *testing.T) {
	dbURL := accDatabase(t)
	sv := accService(t, dbURL)
	grantID := accGrantOf(t, sv, func() string { access, _ := accTokens(t, sv, "ada"); return access }())

	down := New(accURL, accDown(t, dbURL), Fake{}, accDomain)
	if _, ok, err := down.Author(context.Background(), grantID); err == nil || ok {
		t.Errorf("Author with Postgres down: ok %v, err %v; want false and an error", ok, err)
	}
}

// TestAcceptanceStoreErrorsWithPostgresDown checks that each store method returns an error, not a refusal,
// when Postgres fails.
func TestAcceptanceStoreErrorsWithPostgresDown(t *testing.T) {
	ctx := context.Background()
	s := NewStore(accDown(t, accDatabase(t)))
	calls := map[string]func() error{
		"AddGrant": func() error { _, err := s.AddGrant(ctx, Grant{Email: "test.ada@kthais.com"}); return err },
		"IssueTokens": func() error {
			_, _, err := s.IssueTokens(ctx, "grant", accT0)
			if errors.Is(err, errNoGrant) {
				return nil // a refusal, which Postgres being down must never look like
			}
			return err
		},
		"LookupAccess":       func() error { _, _, err := s.LookupAccess(ctx, "token", accT0); return err },
		"TakeRefresh":        func() error { _, _, err := s.TakeRefresh(ctx, "token", accT0); return err },
		"PeekRefresh":        func() error { _, _, _, err := s.PeekRefresh(ctx, "token", accT0); return err },
		"SetIdentityRefresh": func() error { return s.SetIdentityRefresh(ctx, "grant", "token") },
		"Grant":              func() error { _, _, err := s.Grant(ctx, "grant"); return err },
		"DeleteGrant":        func() error { return s.DeleteGrant(ctx, "grant") },
		"AddCode":            func() error { _, err := s.AddCode(ctx, "grant", "c", "r", accT0); return err },
		"TakeCode":           func() error { _, _, err := s.TakeCode(ctx, "code", accT0); return err },
		"AddPending":         func() error { _, err := s.AddPending(ctx, pending{}, accT0); return err },
		"TakePending":        func() error { _, _, err := s.TakePending(ctx, "state", accT0); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(); err == nil {
				t.Errorf("%s with Postgres down returned no error", name)
			}
		})
	}
}
