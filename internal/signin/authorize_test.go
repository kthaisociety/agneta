package signin

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// claudeAuthorize returns the /oauth/authorize query Claude sends, with one parameter changed by edit.
func claudeAuthorize(edit func(url.Values)) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {claudeClientID},
		"redirect_uri":          {claudeRedirectURI},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {"claude-state"},
		"resource":              {testURL + "/mcp"},
	}
	if edit != nil {
		edit(q)
	}
	return "/oauth/authorize?" + q.Encode()
}

// get sends GET path to sv's routes, as a browser would, without following redirects.
func get(sv *Service, path string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	sv.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// TestAuthorizeRejectsAnythingButClaude checks that every wrong parameter gets a 400 and no redirect.
func TestAuthorizeRejectsAnythingButClaude(t *testing.T) {
	tests := map[string]func(url.Values){
		"other client":        func(q url.Values) { q.Set("client_id", "https://evil.example/client") },
		"other redirect_uri":  func(q url.Values) { q.Set("redirect_uri", "https://evil.example/callback") },
		"no challenge":        func(q url.Values) { q.Del("code_challenge") },
		"plain PKCE":          func(q url.Values) { q.Set("code_challenge_method", "plain") },
		"implicit flow":       func(q url.Values) { q.Set("response_type", "token") },
		"other resource":      func(q url.Values) { q.Set("resource", "https://evil.example/mcp") },
		"no client_id at all": func(q url.Values) { q.Del("client_id") },
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			rec := get(New(quiet, testURL, nil, Fake{}, testDomain), claudeAuthorize(edit))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("redirected to %q, want no redirect", loc)
			}
		})
	}
}

// TestAuthorizeWithPostgresDownIsAServerError checks that starting a sign-in answers a server error, not a
// redirect, when Postgres fails, and that the failure is logged.
func TestAuthorizeWithPostgresDownIsAServerError(t *testing.T) {
	var logs bytes.Buffer
	sv := New(slog.New(slog.NewTextHandler(&logs, nil)), testURL, closedPool(t, testDatabase(t)), Fake{}, testDomain)
	rec := get(sv, claudeAuthorize(func(q url.Values) { q.Del("resource") }))
	isServerError(t, "authorize", rec.Code)
	if !strings.Contains(logs.String(), "sign-in storage failed") {
		t.Errorf("logs = %q, want the storage failure", logs.String())
	}
}

// startSignIn sends the browser to /oauth/authorize as Claude does and returns the state agneta passed to the
// fake sign-in page.
func startSignIn(t *testing.T, sv *Service) string {
	t.Helper()
	rec := get(sv, claudeAuthorize(nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize: status = %d, want 302 (body %q)", rec.Code, rec.Body.String())
	}
	toIdentity, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || toIdentity.Path != "/fake-identity/sign-in" || toIdentity.Query().Get("state") == "" {
		t.Fatalf("authorize redirected to %q, want the fake sign-in page with a state", rec.Header().Get("Location"))
	}
	return toIdentity.Query().Get("state")
}

// callback is the browser coming back from the fake sign-in page as the person key, with state.
func callback(sv *Service, key, state string) *httptest.ResponseRecorder {
	return get(sv, "/auth/callback?"+url.Values{"code": {fakeCodePrefix + key}, "state": {state}}.Encode())
}

// signIn signs the fake person key in through the browser part: authorize, then the callback the fake sign-in
// page links to. It returns the callback's answer.
func signIn(t *testing.T, sv *Service, key string) *httptest.ResponseRecorder {
	t.Helper()
	return callback(sv, key, startSignIn(t, sv))
}

// codeIn returns the code in a callback's redirect back to Claude, failing unless there is one.
func codeIn(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	back, err := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || err != nil || back.Query().Get("code") == "" {
		t.Fatalf("callback: status %d, Location %q; want a 302 to Claude with a code (body %q)",
			rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	return back.Query().Get("code")
}

// TestSignInSendsClaudeACode checks the whole browser part: Claude's callback gets a code and its own
// state back, and Claude's PKCE verifier trades the code for Ada's tokens.
func TestSignInSendsClaudeACode(t *testing.T) {
	sv := testService(t, testDatabase(t))
	rec := signIn(t, sv, "ada")
	if rec.Code != http.StatusFound {
		t.Fatalf("callback: status = %d, want 302 (body %q)", rec.Code, rec.Body.String())
	}
	back, _ := url.Parse(rec.Header().Get("Location"))
	if got := back.Scheme + "://" + back.Host + back.Path; got != claudeRedirectURI {
		t.Fatalf("callback redirected to %q, want Claude's callback", got)
	}
	if back.Query().Get("state") != "claude-state" {
		t.Errorf("state = %q, want Claude's own state back", back.Query().Get("state"))
	}
	status, body := postToken(t, sv, trade(back.Query().Get("code"), nil))
	access, _ := body["access_token"].(string)
	if status != http.StatusOK || access == "" {
		t.Fatalf("trading the code with Claude's verifier: %d %v, want 200 with an access token", status, body)
	}
	g, ok, err := sv.Author(context.Background(), grantOf(t, sv, access))
	if err != nil || !ok || g.Email != "test.ada@kthais.com" {
		t.Errorf("Author = %+v, %v, %v; want test.ada@kthais.com", g, ok, err)
	}
}

// TestSignInInProgressSurvivesRestart checks that a sign-in started before a restart finishes after it.
func TestSignInInProgressSurvivesRestart(t *testing.T) {
	dbURL := testDatabase(t)
	state := startSignIn(t, testService(t, dbURL))

	codeIn(t, callback(testService(t, dbURL), "ada", state))
}

// TestSignInRefusesOtherDomains checks that test.bo@kthais.example is refused at sign-in with the reconnect
// page and no code.
func TestSignInRefusesOtherDomains(t *testing.T) {
	rec := signIn(t, testService(t, testDatabase(t)), "bo")
	if rec.Code != http.StatusForbidden || rec.Header().Get("Location") != "" {
		t.Fatalf("callback for bo: status %d, Location %q; want 403 and no redirect", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(rec.Body.String(), "connect again") {
		t.Errorf("callback for bo: body %q, want the reconnect page", rec.Body.String())
	}
}

// TestSignInRefusalNamesTheEmailAndDomain checks that the page refusing test.bo@kthais.example names the email
// used and the domain to use instead.
func TestSignInRefusalNamesTheEmailAndDomain(t *testing.T) {
	body := signIn(t, testService(t, testDatabase(t)), "bo").Body.String()
	if !strings.Contains(body, "test.bo@kthais.example") || !strings.Contains(body, "kthais.com account") {
		t.Errorf("body = %q, want it to name the email and the allowed domain", body)
	}
}

// TestCallbackNeedsAFreshState checks that a made-up or reused state is refused.
func TestCallbackNeedsAFreshState(t *testing.T) {
	sv := testService(t, testDatabase(t))
	if rec := get(sv, "/auth/callback?code=fake-code-ada&state=made-up"); rec.Code != http.StatusBadRequest {
		t.Errorf("made-up state: status = %d, want 400", rec.Code)
	}
	rec := get(sv, claudeAuthorize(nil))
	state := strings.SplitN(rec.Header().Get("Location"), "state=", 2)[1]
	get(sv, "/auth/callback?code=fake-code-ada&state="+state) // first use, whatever it answers
	if rec := get(sv, "/auth/callback?code=fake-code-ada&state="+state); rec.Code != http.StatusBadRequest {
		t.Errorf("reused state: status = %d, want 400", rec.Code)
	}
}

// TestSignInFinishesOnceAcrossRestart checks that a sign-in state used before a restart is refused after it.
func TestSignInFinishesOnceAcrossRestart(t *testing.T) {
	dbURL := testDatabase(t)
	before := testService(t, dbURL)
	state := startSignIn(t, before)
	codeIn(t, callback(before, "ada", state))

	if rec := callback(testService(t, dbURL), "ada", state); rec.Code != http.StatusBadRequest {
		t.Errorf("second callback: status %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}
}

// TestCallbackWithAFailedSignInIsABadGateway checks that a callback whose code identity-service doesn't know
// answers 502 and no redirect.
func TestCallbackWithAFailedSignInIsABadGateway(t *testing.T) {
	sv := testService(t, testDatabase(t))
	rec := callback(sv, "nobody", startSignIn(t, sv))
	if rec.Code != http.StatusBadGateway || rec.Header().Get("Location") != "" {
		t.Errorf("callback with an unknown code: status %d, Location %q; want 502 and no redirect",
			rec.Code, rec.Header().Get("Location"))
	}
}

// TestFailedSignInCannotBeFinished checks that a sign-in identity-service failed is spent: the same state is
// refused afterwards.
func TestFailedSignInCannotBeFinished(t *testing.T) {
	sv := testService(t, testDatabase(t))
	state := startSignIn(t, sv)
	callback(sv, "nobody", state)

	if rec := callback(sv, "ada", state); rec.Code != http.StatusBadRequest {
		t.Errorf("callback after a failed sign-in: status %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}
}

// TestCallbackSurvivesPostgresFailure checks that a callback that failed on Postgres answers a server error and
// spends nothing: the same sign-in finishes once Postgres is back.
func TestCallbackSurvivesPostgresFailure(t *testing.T) {
	dbURL := testDatabase(t)
	state := startSignIn(t, testService(t, dbURL))

	isServerError(t, "callback", callback(downService(t, dbURL), "ada", state).Code)
	codeIn(t, callback(testService(t, dbURL), "ada", state))
}
