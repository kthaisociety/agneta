package signin

import (
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Claude is the only OAuth client agneta accepts: its published identity (CIMD) and its one callback.
// Both are the same for every claude.ai user (docs/adr/0003).
const (
	claudeClientID    = "https://claude.ai/oauth/mcp-oauth-client-metadata"
	claudeRedirectURI = "https://claude.ai/api/mcp/auth_callback"
)

// serveAuthorize is where Claude sends the Advisor's browser to sign in (story steps 6 to 8). It checks
// that the request really comes from Claude, remembers it, and sends the browser on to identity-service.
//
// A bad request gets a plain 400 and is never redirected: redirecting to an unchecked redirect_uri would
// let anyone use agneta to send people to a site of their choice.
func (sv *Service) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Get("client_id") != claudeClientID:
		http.Error(w, "Unknown client: only Claude can connect to agneta.", http.StatusBadRequest)
		return
	case q.Get("redirect_uri") != claudeRedirectURI:
		http.Error(w, "Unknown redirect_uri.", http.StatusBadRequest)
		return
	case q.Get("response_type") != "code":
		http.Error(w, "response_type must be code.", http.StatusBadRequest)
		return
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		http.Error(w, "PKCE with code_challenge_method S256 is required.", http.StatusBadRequest)
		return
	case q.Has("resource") && q.Get("resource") != sv.publicURL+"/mcp":
		http.Error(w, "Unknown resource.", http.StatusBadRequest)
		return
	}

	state := sv.store.AddPending(pending{
		claudeState: q.Get("state"),
		challenge:   q.Get("code_challenge"),
		redirectURI: q.Get("redirect_uri"),
	}, time.Now())
	http.Redirect(w, r, sv.identity.SignInURL(state), http.StatusFound)
}

// serveCallback is where identity-service sends the browser back after sign-in (story steps 10 to 15).
// It finds Claude's request again, asks identity-service who signed in, checks the email domain, saves the
// grant, and sends the browser back to Claude with a one-time code.
func (sv *Service) serveCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, ok := sv.store.TakePending(q.Get("state"), time.Now())
	if !ok {
		http.Error(w, "This sign-in has expired or was already used. Close this window and connect again from Claude.",
			http.StatusBadRequest)
		return
	}

	g, err := sv.identity.Finish(r.Context(), q.Get("code"))
	if err != nil {
		http.Error(w, "Sign-in failed. Close this window and connect again from Claude.", http.StatusBadGateway)
		return
	}
	if !allowedEmail(g.Email, sv.allowedDomain) {
		// Plain text, so the email can't inject anything into the page.
		http.Error(w, fmt.Sprintf("You signed in as %s. Close this window and connect again with your %s account.",
			g.Email, sv.allowedDomain), http.StatusForbidden)
		return
	}

	grantID := sv.store.AddGrant(g)
	code := sv.store.AddCode(grantID, p.challenge, p.redirectURI, time.Now())
	back := url.Values{"code": {code}}
	if p.claudeState != "" {
		back.Set("state", p.claudeState)
	}
	http.Redirect(w, r, p.redirectURI+"?"+back.Encode(), http.StatusFound)
}
