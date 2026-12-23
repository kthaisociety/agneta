package signin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	testURL    = "https://agneta.example.com"
	testDomain = "kthais.com" // the default AUTH_ALLOWED_EMAIL_DOMAIN, which the fake's people are made for
)

// testService starts agneta's sign-in with the fake on dbURL, as a fresh process would. A second testService on
// the same dbURL is a restart, or another replica.
func testService(t *testing.T, dbURL string) *Service {
	t.Helper()
	return New(quiet, testURL, openPool(t, dbURL), Fake{}, testDomain)
}

// downService is a Service on dbURL while Postgres is down.
func downService(t *testing.T, dbURL string) *Service {
	t.Helper()
	return New(quiet, testURL, closedPool(t, dbURL), Fake{}, testDomain)
}

// protect wraps, in sv's token check, a handler that answers 200 with the caller's grant ID.
func protect(sv *Service) http.Handler {
	return sv.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(auth.TokenInfoFromContext(r.Context()).UserID))
	}))
}

// call sends GET /mcp to h with the given Authorization header ("" sends none).
func call(h http.Handler, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// callMCP calls /mcp on sv with access as the bearer token.
func callMCP(sv *Service, access string) *httptest.ResponseRecorder {
	return call(protect(sv), "Bearer "+access)
}

// grantOf returns the grant ID behind access on sv, failing unless /mcp lets it through.
func grantOf(t *testing.T, sv *Service, access string) string {
	t.Helper()
	rec := callMCP(sv, access)
	if rec.Code != http.StatusOK || rec.Body.String() == "" {
		t.Fatalf("/mcp with the access token: status %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// isServerError fails the test unless status is a 5xx.
func isServerError(t *testing.T, what string, status int) {
	t.Helper()
	if status < 500 || status > 599 {
		t.Fatalf("%s with Postgres down: status %d, want a server error (5xx)", what, status)
	}
}

// revokedCy signs cy in on one replica and has the next refresh revoke them there. It returns the database,
// cy's grant ID, and the access and refresh token cy held.
func revokedCy(t *testing.T) (dbURL, grantID, access, refresh string) {
	t.Helper()
	dbURL = testDatabase(t)
	sv := testService(t, dbURL)
	access, refresh = tokensFor(t, sv, "cy")
	grantID = grantOf(t, sv, access)
	if status, body := postToken(t, sv, refreshWith(refresh)); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("refresh for cy: status %d, %v; want 400 invalid_grant", status, body)
	}
	return dbURL, grantID, access, refresh
}

// TestProtectRejectsWithoutAValidToken checks that a missing or unknown token gets 401 and the pointer
// Claude follows to start signing in.
func TestProtectRejectsWithoutAValidToken(t *testing.T) {
	h := protect(testService(t, testDatabase(t)))
	for _, authorization := range []string{"", "Bearer not-a-token", "Basic abc"} {
		t.Run(authorization, func(t *testing.T) {
			rec := call(h, authorization)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			want := `resource_metadata="` + testURL + `/.well-known/oauth-protected-resource/mcp"`
			if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, want) {
				t.Errorf("WWW-Authenticate = %q, want it to contain %s", got, want)
			}
		})
	}
}

// TestAccessTokenSurvivesRestart checks that /mcp accepts, after a restart, an access token given out before it.
func TestAccessTokenSurvivesRestart(t *testing.T) {
	dbURL := testDatabase(t)
	access, _ := tokensFor(t, testService(t, dbURL), "ada")

	grantOf(t, testService(t, dbURL), access)
}

// TestAuthorSurvivesRestart checks that, after a restart, Author still finds who is behind a grant.
func TestAuthorSurvivesRestart(t *testing.T) {
	dbURL := testDatabase(t)
	access, _ := tokensFor(t, testService(t, dbURL), "ada")
	after := testService(t, dbURL)

	g, ok, err := after.Author(context.Background(), grantOf(t, after, access))
	if err != nil || !ok || g.Email != "test.ada@kthais.com" {
		t.Errorf("Author = %+v, %v, %v; want test.ada@kthais.com, true, nil", g, ok, err)
	}
}

// TestRevokedAccessTokenStopsWorking checks that once cy is revoked, their access token is refused, on every
// replica.
func TestRevokedAccessTokenStopsWorking(t *testing.T) {
	dbURL, _, access, _ := revokedCy(t)
	if rec := callMCP(testService(t, dbURL), access); rec.Code != http.StatusUnauthorized {
		t.Errorf("/mcp with cy's access token: status %d, want 401", rec.Code)
	}
}

// TestRevokedGrantHasNoAuthor checks that once cy is revoked, Author finds nobody behind their grant, without an
// error.
func TestRevokedGrantHasNoAuthor(t *testing.T) {
	dbURL, grantID, _, _ := revokedCy(t)
	if g, ok, err := testService(t, dbURL).Author(context.Background(), grantID); ok || err != nil {
		t.Errorf("Author = %+v, %v, %v; want nobody, false, nil", g, ok, err)
	}
}

// TestMCPWithPostgresDownIsAServerError checks that /mcp answers a server error, not 401, when Postgres can't
// check the token.
func TestMCPWithPostgresDownIsAServerError(t *testing.T) {
	dbURL := testDatabase(t)
	access, _ := tokensFor(t, testService(t, dbURL), "ada")

	isServerError(t, "/mcp", callMCP(downService(t, dbURL), access).Code)
}

// TestAuthorWithPostgresDownIsAnError checks that Author returns an error, not "grant ended", when Postgres
// fails.
func TestAuthorWithPostgresDownIsAnError(t *testing.T) {
	dbURL := testDatabase(t)
	sv := testService(t, dbURL)
	access, _ := tokensFor(t, sv, "ada")
	grantID := grantOf(t, sv, access)

	if _, ok, err := downService(t, dbURL).Author(context.Background(), grantID); err == nil || ok {
		t.Errorf("Author with Postgres down: ok %v, err %v; want false and an error", ok, err)
	}
}

// getJSON serves GET path from sv's routes and decodes the JSON answer.
func getJSON(t *testing.T, sv *Service, path string) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	sv.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200", path, rec.Code)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return doc
}

// TestProtectedResourceMetadata checks both URLs Claude may try, and that they name agneta as the sign-in.
func TestProtectedResourceMetadata(t *testing.T) {
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		t.Run(path, func(t *testing.T) {
			doc := getJSON(t, New(quiet, testURL, nil, Fake{}, testDomain), path)
			if doc["resource"] != testURL+"/mcp" {
				t.Errorf("resource = %v, want %s/mcp", doc["resource"], testURL)
			}
			servers, _ := doc["authorization_servers"].([]any)
			if len(servers) != 1 || servers[0] != testURL {
				t.Errorf("authorization_servers = %v, want [%s]", servers, testURL)
			}
		})
	}
}

// TestAuthServerMetadata checks the fields Claude needs to sign in with its published client ID.
func TestAuthServerMetadata(t *testing.T) {
	doc := getJSON(t, New(quiet, testURL, nil, Fake{}, testDomain), "/.well-known/oauth-authorization-server")
	checks := map[string]any{
		"issuer":                                testURL,
		"authorization_endpoint":                testURL + "/oauth/authorize",
		"token_endpoint":                        testURL + "/oauth/token",
		"client_id_metadata_document_supported": true,
	}
	for field, want := range checks {
		if doc[field] != want {
			t.Errorf("%s = %v, want %v", field, doc[field], want)
		}
	}
	for field, want := range map[string]string{
		"code_challenge_methods_supported":      "S256",
		"token_endpoint_auth_methods_supported": "none",
	} {
		list, _ := doc[field].([]any)
		if len(list) != 1 || list[0] != want {
			t.Errorf("%s = %v, want [%s]", field, doc[field], want)
		}
	}
}
