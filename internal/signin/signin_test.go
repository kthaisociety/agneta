package signin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

const testURL = "https://agneta.example.com"

// protected returns a service on a new, migrated database and its Protect-wrapped handler, which answers 200
// with the grant ID it was given. The test is skipped without TEST_DATABASE_URL.
func protected(t *testing.T) (*Service, http.Handler) {
	t.Helper()
	sv := accService(t, accDatabase(t))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(auth.TokenInfoFromContext(r.Context()).UserID))
	})
	return sv, sv.Protect(next)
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

// TestProtectRejectsWithoutAValidToken checks that a missing or unknown token gets 401 and the pointer
// Claude follows to start signing in.
func TestProtectRejectsWithoutAValidToken(t *testing.T) {
	_, h := protected(t)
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

// TestProtectLetsAValidTokenThrough checks that a fresh access token reaches the MCP handler with its grant ID.
func TestProtectLetsAValidTokenThrough(t *testing.T) {
	sv, h := protected(t)
	grantID, err := sv.store.AddGrant(context.Background(), Grant{Subject: "is-user-1", Email: "test.ada@kthais.com"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	access, _, err := sv.store.IssueTokens(context.Background(), grantID, time.Now())
	if err != nil {
		t.Fatalf("IssueTokens: %v", err)
	}
	rec := call(h, "Bearer "+access)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != grantID {
		t.Errorf("handler saw grant %q, want %q", got, grantID)
	}
}

// TestProtectRejectsADeletedGrant checks that a token stops working once its grant is gone.
func TestProtectRejectsADeletedGrant(t *testing.T) {
	sv, h := protected(t)
	ctx := context.Background()
	grantID, err := sv.store.AddGrant(ctx, Grant{Subject: "is-user-1", Email: "test.ada@kthais.com"})
	if err != nil {
		t.Fatalf("AddGrant: %v", err)
	}
	access, _, err := sv.store.IssueTokens(ctx, grantID, time.Now())
	if err != nil {
		t.Fatalf("IssueTokens: %v", err)
	}
	if err := sv.store.DeleteGrant(ctx, grantID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if rec := call(h, "Bearer "+access); rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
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
			doc := getJSON(t, New(testURL, nil, Fake{}, accDomain), path)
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
	doc := getJSON(t, New(testURL, nil, Fake{}, accDomain), "/.well-known/oauth-authorization-server")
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
