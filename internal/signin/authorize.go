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

// serveAuthorize is where Claude sends the Advisor's browser to sign in. It checks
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

	state, err := sv.store.AddPending(r.Context(), pending{
		claudeState: q.Get("state"),
		challenge:   q.Get("code_challenge"),
		redirectURI: q.Get("redirect_uri"),
	}, time.Now())
	if err != nil {
		sv.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, sv.identity.SignInURL(state), http.StatusFound)
}

// serveCallback is where identity-service sends the browser back after sign-in.
// It finds Claude's request again, asks identity-service who signed in, checks the email domain, saves the
// grant, and sends the browser back to Claude with a one-time code. The sign-in in progress is spent in the same
// transaction that saves the grant and the code (docs/adr/0005), and identity-service is asked outside any
// transaction (docs/adr/0006).
func (sv *Service) serveCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	_, ok, err := sv.store.peekPending(r.Context(), state, time.Now())
	if err != nil {
		sv.unavailable(w, r, err)
		return
	}
	if !ok {
		expired(w)
		return
	}

	g, err := sv.identity.Finish(r.Context(), q.Get("code"))
	if err != nil {
		sv.failPending(w, r, state, "Sign-in failed. Close this window and connect again from Claude.",
			http.StatusBadGateway)
		return
	}
	if !allowedEmail(g.Email, sv.allowedDomain) {
		// Plain text, so the email can't inject anything into the page.
		sv.failPending(w, r, state, fmt.Sprintf(
			"You signed in as %s. Close this window and connect again with your %s account.",
			g.Email, sv.allowedDomain), http.StatusForbidden)
		return
	}

	var p pending
	var code string
	err = sv.store.inTx(r.Context(), func(tx *Store) error {
		var err error
		if p, ok, err = tx.TakePending(r.Context(), state, time.Now()); err != nil || !ok {
			return err
		}
		grantID, err := tx.AddGrant(r.Context(), g)
		if err != nil {
			return err
		}
		code, err = tx.AddCode(r.Context(), grantID, p.challenge, p.redirectURI, time.Now())
		return err
	})
	if err != nil {
		sv.unavailable(w, r, err)
		return
	}
	if !ok {
		expired(w)
		return
	}

	back := url.Values{"code": {code}}
	if p.claudeState != "" {
		back.Set("state", p.claudeState)
	}
	http.Redirect(w, r, p.redirectURI+"?"+back.Encode(), http.StatusFound)
}

// expired answers a callback whose sign-in is unknown, expired or already finished.
func expired(w http.ResponseWriter) {
	http.Error(w, "This sign-in has expired or was already used. Close this window and connect again from Claude.",
		http.StatusBadRequest)
}

// failPending ends a sign-in without a code: it spends the sign-in, so it can't be finished again, and answers
// with msg and status. If Postgres fails it answers with a server error instead.
func (sv *Service) failPending(w http.ResponseWriter, r *http.Request, state, msg string, status int) {
	if _, _, err := sv.store.TakePending(r.Context(), state, time.Now()); err != nil {
		sv.unavailable(w, r, err)
		return
	}
	http.Error(w, msg, status)
}
