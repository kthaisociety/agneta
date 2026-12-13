package signin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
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
			rec := get(New(testURL, nil, Fake{}, accDomain), claudeAuthorize(edit))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("redirected to %q, want no redirect", loc)
			}
		})
	}
}

// signIn signs the fake person key in through the browser part: authorize, then the callback the fake sign-in
// page links to. It returns the callback's answer.
func signIn(t *testing.T, sv *Service, key string) *httptest.ResponseRecorder {
	t.Helper()
	rec := get(sv, claudeAuthorize(nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize: status = %d, want 302 (body %q)", rec.Code, rec.Body.String())
	}
	toIdentity, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || toIdentity.Path != "/fake-identity/sign-in" {
		t.Fatalf("authorize redirected to %q, want the fake sign-in page", rec.Header().Get("Location"))
	}
	state := toIdentity.Query().Get("state")
	return get(sv, "/auth/callback?"+url.Values{"code": {fakeCodePrefix + key}, "state": {state}}.Encode())
}

// TestSignInSendsClaudeACode checks the whole browser part: Claude's callback gets a code and its own
// state back, and the code leads to Ada's grant with Claude's challenge.
func TestSignInSendsClaudeACode(t *testing.T) {
	sv := accService(t, accDatabase(t))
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
	ctx := context.Background()
	c, ok, err := sv.store.TakeCode(ctx, back.Query().Get("code"), time.Now())
	if err != nil || !ok {
		t.Fatalf("the code Claude got isn't a valid code: %v, %v", ok, err)
	}
	if c.challenge != testChallenge || c.redirectURI != claudeRedirectURI {
		t.Errorf("code = %+v, want Claude's challenge and redirect URI", c)
	}
	if g, ok, err := sv.store.Grant(ctx, c.grantID); err != nil || !ok || g.Email != "test.ada@kthais.com" {
		t.Errorf("grant = %+v, %v, %v; want test.ada@kthais.com", g, ok, err)
	}
}

// TestSignInRefusesOtherDomains checks that test.bo@kthais.example gets the reconnect page and Claude gets no code.
func TestSignInRefusesOtherDomains(t *testing.T) {
	rec := signIn(t, accService(t, accDatabase(t)), "bo")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("redirected to %q, want no redirect", loc)
	}
	if body := rec.Body.String(); !strings.Contains(body, "test.bo@kthais.example") || !strings.Contains(body, "kthais.com account") {
		t.Errorf("body = %q, want it to name the email and the allowed domain", body)
	}
}

// TestCallbackNeedsAFreshState checks that a made-up or reused state is refused.
func TestCallbackNeedsAFreshState(t *testing.T) {
	sv := accService(t, accDatabase(t))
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
