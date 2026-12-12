//go:build stale17

// Left out of the build on the 17-postgres-sign-ins branch: written against the in-memory store and the old
// signatures. refactor-ticket reconciles it with the acceptance tests, then drops this tag.

package signin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// postToken sends POST /oauth/token with form, as Claude's server does, and decodes the JSON answer.
func postToken(t *testing.T, sv *Service, form url.Values) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	sv.Register(mux)
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("token answer isn't JSON: %v (%q)", err, rec.Body.String())
	}
	return rec.Code, body
}

// codeFor signs the fake person key in through the browser part and returns the code Claude would get.
func codeFor(t *testing.T, sv *Service, key string) string {
	t.Helper()
	rec := signIn(t, sv, key)
	back, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || back.Query().Get("code") == "" {
		t.Fatalf("sign-in gave no code (status %d, body %q)", rec.Code, rec.Body.String())
	}
	return back.Query().Get("code")
}

// trade is the form Claude sends to trade a code, with one field changed by edit.
func trade(code string, edit func(url.Values)) url.Values {
	f := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {claudeClientID},
		"code":          {code},
		"redirect_uri":  {claudeRedirectURI},
		"code_verifier": {testVerifier},
	}
	if edit != nil {
		edit(f)
	}
	return f
}

// refreshWith is the form Claude sends to refresh.
func refreshWith(token string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "client_id": {claudeClientID}, "refresh_token": {token}}
}

// tokensFor signs key in and trades the code, returning the access and refresh token.
func tokensFor(t *testing.T, sv *Service, key string) (access, refresh string) {
	t.Helper()
	status, body := postToken(t, sv, trade(codeFor(t, sv, key), nil))
	if status != http.StatusOK {
		t.Fatalf("trading the code: status %d, %v", status, body)
	}
	access, _ = body["access_token"].(string)
	refresh, _ = body["refresh_token"].(string)
	return access, refresh
}

// TestCodeBecomesTokens checks that the code and verifier give working tokens, once.
func TestCodeBecomesTokens(t *testing.T) {
	sv := New(testURL, Fake{}, "example.com")
	code := codeFor(t, sv, "ada")
	status, body := postToken(t, sv, trade(code, nil))
	if status != http.StatusOK {
		t.Fatalf("status = %d (%v), want 200", status, body)
	}
	if body["token_type"] != "Bearer" || body["expires_in"] != float64(3600) || body["refresh_token"] == "" {
		t.Errorf("answer = %v, want a Bearer token for 3600 s and a refresh token", body)
	}
	if _, ok := sv.store.LookupAccess(body["access_token"].(string), time.Now()); !ok {
		t.Error("the access token doesn't work")
	}
	if status, body := postToken(t, sv, trade(code, nil)); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("trading the same code again: %d %v, want 400 invalid_grant", status, body)
	}
}

// TestCodeTradeRejections checks every way a trade must fail, and that the failed code can't be retried.
func TestCodeTradeRejections(t *testing.T) {
	tests := []struct {
		name       string
		edit       func(url.Values)
		wantStatus int
		wantError  string
	}{
		{"wrong verifier", func(f url.Values) { f.Set("code_verifier", "not-the-secret") }, 400, "invalid_grant"},
		{"no verifier", func(f url.Values) { f.Del("code_verifier") }, 400, "invalid_grant"},
		{"other redirect_uri", func(f url.Values) { f.Set("redirect_uri", "https://evil.example/cb") }, 400, "invalid_grant"},
		{"unknown code", func(f url.Values) { f.Set("code", "made-up") }, 400, "invalid_grant"},
		{"other client", func(f url.Values) { f.Set("client_id", "https://evil.example/client") }, 401, "invalid_client"},
		{"other grant type", func(f url.Values) { f.Set("grant_type", "password") }, 400, "unsupported_grant_type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sv := New(testURL, Fake{}, "example.com")
			code := codeFor(t, sv, "ada")
			status, body := postToken(t, sv, trade(code, tt.edit))
			if status != tt.wantStatus || body["error"] != tt.wantError {
				t.Errorf("got %d %v, want %d %s", status, body, tt.wantStatus, tt.wantError)
			}
		})
	}
}

// TestRefreshGivesNewTokens checks the hourly refresh: a new pair, and the old refresh token spent.
func TestRefreshGivesNewTokens(t *testing.T) {
	sv := New(testURL, Fake{}, "example.com")
	_, refresh := tokensFor(t, sv, "ada")
	status, body := postToken(t, sv, refreshWith(refresh))
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v, want 200", status, body)
	}
	if body["refresh_token"] == refresh {
		t.Error("refresh gave back the same refresh token, want a new one")
	}
	if _, ok := sv.store.LookupAccess(body["access_token"].(string), time.Now()); !ok {
		t.Error("the new access token doesn't work")
	}
	if status, body := postToken(t, sv, refreshWith(refresh)); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("reusing the old refresh token: %d %v, want 400 invalid_grant", status, body)
	}
}

// TestRefreshEndsARevokedGrant checks that when identity-service revokes cy, the refresh fails and cy's
// access token stops working too.
func TestRefreshEndsARevokedGrant(t *testing.T) {
	sv := New(testURL, Fake{}, "example.com")
	access, refresh := tokensFor(t, sv, "cy")
	status, body := postToken(t, sv, refreshWith(refresh))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("refresh for cy: %d %v, want 400 invalid_grant", status, body)
	}
	if _, ok := sv.store.LookupAccess(access, time.Now()); ok {
		t.Error("cy's access token still works after the revocation")
	}
}
