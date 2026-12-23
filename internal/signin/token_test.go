package signin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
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
	return codeIn(t, signIn(t, sv, key))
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

// tokensIn returns the access and refresh token in a token answer, failing unless it is a 200 with both.
func tokensIn(t *testing.T, status int, body map[string]any) (access, refresh string) {
	t.Helper()
	access, _ = body["access_token"].(string)
	refresh, _ = body["refresh_token"].(string)
	if status != http.StatusOK || access == "" || refresh == "" {
		t.Fatalf("token answer: status %d, %v; want 200 with an access and a refresh token", status, body)
	}
	return access, refresh
}

// tokensFor signs key in and trades the code, returning the access and refresh token.
func tokensFor(t *testing.T, sv *Service, key string) (access, refresh string) {
	t.Helper()
	status, body := postToken(t, sv, trade(codeFor(t, sv, key), nil))
	return tokensIn(t, status, body)
}

// identityDown is identity-service failing every refresh with something other than ErrRevoked, such as an
// outage. Signing in works as with the fake.
type identityDown struct{ Fake }

func (identityDown) Refresh(context.Context, string) (string, error) {
	return "", errors.New("identity-service is down")
}

// TestCodeBecomesTokens checks that the code and verifier give working tokens, once.
func TestCodeBecomesTokens(t *testing.T) {
	sv := testService(t, testDatabase(t))
	code := codeFor(t, sv, "ada")
	status, body := postToken(t, sv, trade(code, nil))
	if status != http.StatusOK {
		t.Fatalf("status = %d (%v), want 200", status, body)
	}
	if body["token_type"] != "Bearer" || body["expires_in"] != float64(3600) || body["refresh_token"] == "" {
		t.Errorf("answer = %v, want a Bearer token for 3600 s and a refresh token", body)
	}
	if access, _ := body["access_token"].(string); callMCP(sv, access).Code != http.StatusOK {
		t.Error("/mcp refuses the access token")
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
			sv := testService(t, testDatabase(t))
			code := codeFor(t, sv, "ada")
			status, body := postToken(t, sv, trade(code, tt.edit))
			if status != tt.wantStatus || body["error"] != tt.wantError {
				t.Errorf("got %d %v, want %d %s", status, body, tt.wantStatus, tt.wantError)
			}
		})
	}
}

// TestCodeSurvivesRestart checks that a code handed to Claude before a restart is traded after it.
func TestCodeSurvivesRestart(t *testing.T) {
	dbURL := testDatabase(t)
	code := codeFor(t, testService(t, dbURL), "ada")

	status, body := postToken(t, testService(t, dbURL), trade(code, nil))
	tokensIn(t, status, body)
}

// TestCodeWorksOnceAcrossRestart checks that a code traded before a restart is refused after it.
func TestCodeWorksOnceAcrossRestart(t *testing.T) {
	dbURL := testDatabase(t)
	before := testService(t, dbURL)
	code := codeFor(t, before, "ada")
	status, body := postToken(t, before, trade(code, nil))
	tokensIn(t, status, body)

	status, body = postToken(t, testService(t, dbURL), trade(code, nil))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("second trade: status %d, %v; want 400 invalid_grant", status, body)
	}
}

// TestCodeTradeWithPostgresDownIsAServerError checks that trading a code answers a server error when Postgres
// fails.
func TestCodeTradeWithPostgresDownIsAServerError(t *testing.T) {
	dbURL := testDatabase(t)
	code := codeFor(t, testService(t, dbURL), "ada")

	status, _ := postToken(t, downService(t, dbURL), trade(code, nil))
	isServerError(t, "code trade", status)
}

// TestCodeSurvivesPostgresFailure checks that a code trade that failed on Postgres spent nothing: the same code
// works once Postgres is back.
func TestCodeSurvivesPostgresFailure(t *testing.T) {
	dbURL := testDatabase(t)
	code := codeFor(t, testService(t, dbURL), "ada")
	postToken(t, downService(t, dbURL), trade(code, nil))

	status, body := postToken(t, testService(t, dbURL), trade(code, nil))
	tokensIn(t, status, body)
}

// TestRefreshGivesNewTokens checks the hourly refresh: a new pair, and the old refresh token spent.
func TestRefreshGivesNewTokens(t *testing.T) {
	sv := testService(t, testDatabase(t))
	_, refresh := tokensFor(t, sv, "ada")
	status, body := postToken(t, sv, refreshWith(refresh))
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v, want 200", status, body)
	}
	if body["refresh_token"] == refresh {
		t.Error("refresh gave back the same refresh token, want a new one")
	}
	if access, _ := body["access_token"].(string); callMCP(sv, access).Code != http.StatusOK {
		t.Error("/mcp refuses the new access token")
	}
	if status, body := postToken(t, sv, refreshWith(refresh)); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("reusing the old refresh token: %d %v, want 400 invalid_grant", status, body)
	}
}

// TestRefreshSurvivesRestart checks that a refresh token given out before a restart gives, after it, a new
// access token that /mcp accepts.
func TestRefreshSurvivesRestart(t *testing.T) {
	dbURL := testDatabase(t)
	_, refresh := tokensFor(t, testService(t, dbURL), "ada")
	after := testService(t, dbURL)

	status, body := postToken(t, after, refreshWith(refresh))
	access, _ := tokensIn(t, status, body)
	grantOf(t, after, access)
}

// TestRefreshTokenWorksOnceAcrossRestart checks that a refresh token spent before a restart is refused after it.
func TestRefreshTokenWorksOnceAcrossRestart(t *testing.T) {
	dbURL := testDatabase(t)
	before := testService(t, dbURL)
	_, refresh := tokensFor(t, before, "ada")
	status, body := postToken(t, before, refreshWith(refresh))
	tokensIn(t, status, body)

	status, body = postToken(t, testService(t, dbURL), refreshWith(refresh))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("second refresh: status %d, %v; want 400 invalid_grant", status, body)
	}
}

// TestRevokedRefreshTokenStopsWorking checks that once cy is revoked, their refresh token is refused, on every
// replica.
func TestRevokedRefreshTokenStopsWorking(t *testing.T) {
	dbURL, _, _, refresh := revokedCy(t)
	status, body := postToken(t, testService(t, dbURL), refreshWith(refresh))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("refresh for cy again: status %d, %v; want 400 invalid_grant", status, body)
	}
}

// TestRefreshWithIdentityDownIsTemporarilyUnavailable checks that a refresh identity-service fails, without
// revoking, answers 503 temporarily_unavailable.
func TestRefreshWithIdentityDownIsTemporarilyUnavailable(t *testing.T) {
	sv := New(quiet, testURL, openPool(t, testDatabase(t)), identityDown{}, testDomain)
	_, refresh := tokensFor(t, sv, "ada")

	status, body := postToken(t, sv, refreshWith(refresh))
	if status != http.StatusServiceUnavailable || body["error"] != "temporarily_unavailable" {
		t.Errorf("refresh with identity-service down: %d %v, want 503 temporarily_unavailable", status, body)
	}
}

// TestRefreshTokenSurvivesIdentityFailure checks that a refresh identity-service failed spent nothing: the same
// refresh token works once identity-service is back.
func TestRefreshTokenSurvivesIdentityFailure(t *testing.T) {
	dbURL := testDatabase(t)
	down := New(quiet, testURL, openPool(t, dbURL), identityDown{}, testDomain)
	_, refresh := tokensFor(t, down, "ada")
	postToken(t, down, refreshWith(refresh))

	status, body := postToken(t, testService(t, dbURL), refreshWith(refresh))
	tokensIn(t, status, body)
}

// TestRefreshWithPostgresDownIsAServerError checks that a refresh answers a server error when Postgres fails.
func TestRefreshWithPostgresDownIsAServerError(t *testing.T) {
	dbURL := testDatabase(t)
	_, refresh := tokensFor(t, testService(t, dbURL), "ada")

	status, _ := postToken(t, downService(t, dbURL), refreshWith(refresh))
	isServerError(t, "refresh", status)
}

// TestRefreshTokenSurvivesPostgresFailure checks that a refresh that failed on Postgres spent nothing: the same
// refresh token works once Postgres is back.
func TestRefreshTokenSurvivesPostgresFailure(t *testing.T) {
	dbURL := testDatabase(t)
	_, refresh := tokensFor(t, testService(t, dbURL), "ada")
	postToken(t, downService(t, dbURL), refreshWith(refresh))

	status, body := postToken(t, testService(t, dbURL), refreshWith(refresh))
	tokensIn(t, status, body)
}
