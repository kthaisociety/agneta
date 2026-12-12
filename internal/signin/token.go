package signin

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// serveToken is where Claude's server trades for tokens, server to server (RFC 6749 §3.2). The body is a
// form; grant_type says which trade:
//   - authorization_code: the one-time code from sign-in, plus the PKCE verifier
//   - refresh_token: about once an hour, for a fresh pair of tokens
func (sv *Service) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_request", "The body must be a form.")
		return
	}
	if r.PostForm.Get("client_id") != claudeClientID {
		tokenError(w, http.StatusUnauthorized, "invalid_client", "Only Claude can connect to agneta.")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		sv.tradeCode(w, r)
	case "refresh_token":
		sv.refresh(w, r)
	default:
		tokenError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token.")
	}
}

// tradeCode turns a one-time code into tokens, if whoever sends it also proves they started the sign-in.
func (sv *Service) tradeCode(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	c, ok, err := sv.store.TakeCode(r.Context(), f.Get("code"), time.Now())
	if err != nil {
		panic("not implemented: Postgres failed")
	}
	if !ok {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The code is unknown, expired or already used.")
		return
	}
	// The code is spent from here on, so any failure below means Claude has to start the sign-in again.
	if f.Get("redirect_uri") != c.redirectURI || !verifyPKCE(f.Get("code_verifier"), c.challenge) {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The redirect_uri or the PKCE code_verifier doesn't match.")
		return
	}
	sv.issue(w, r, c.grantID)
}

// refresh gives a fresh pair of tokens, if identity-service still lets the person in. Revoked means the
// grant ends; any other identity-service failure keeps the refresh token, so Claude can simply try again.
func (sv *Service) refresh(w http.ResponseWriter, r *http.Request) {
	old := r.PostForm.Get("refresh_token")
	grantID, g, ok, err := sv.store.PeekRefresh(r.Context(), old, time.Now())
	if err != nil {
		panic("not implemented: Postgres failed")
	}
	if !ok {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The refresh token is unknown, expired or already used.")
		return
	}

	// Asked without holding the store's lock: a network call must never block every other request.
	newIdentityToken, err := sv.identity.Refresh(r.Context(), g.RefreshToken)
	if errors.Is(err, ErrRevoked) {
		if err := sv.store.DeleteGrant(r.Context(), grantID); err != nil {
			panic("not implemented: Postgres failed")
		}
		tokenError(w, http.StatusBadRequest, "invalid_grant", "Access has been revoked. Connect again.")
		return
	}
	if err != nil {
		tokenError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Sign-in is unavailable. Try again.")
		return
	}

	// Spend the old token now. If a parallel refresh already spent it, that one wins and this one stops.
	if _, ok, err := sv.store.TakeRefresh(r.Context(), old, time.Now()); err != nil {
		panic("not implemented: Postgres failed")
	} else if !ok {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The refresh token was already used.")
		return
	}
	if err := sv.store.SetIdentityRefresh(r.Context(), grantID, newIdentityToken); err != nil {
		panic("not implemented: Postgres failed")
	}
	sv.issue(w, r, grantID)
}

// issue answers with a fresh access and refresh token for the grant.
func (sv *Service) issue(w http.ResponseWriter, r *http.Request, grantID string) {
	access, refresh, err := sv.store.IssueTokens(r.Context(), grantID, time.Now())
	if err != nil && !errors.Is(err, errNoGrant) {
		panic("not implemented: Postgres failed")
	}
	if err != nil { // the grant was deleted in the meantime
		tokenError(w, http.StatusBadRequest, "invalid_grant", "Access has ended. Connect again.")
		return
	}
	writeToken(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(accessLifetime.Seconds()),
		"refresh_token": refresh,
	})
}

// tokenError answers in the error format of RFC 6749 §5.2, which Claude reads to decide what to do next.
func tokenError(w http.ResponseWriter, status int, code, description string) {
	writeToken(w, status, map[string]any{"error": code, "error_description": description})
}

// writeToken writes a token endpoint answer as JSON. no-store: tokens must never be cached anywhere.
func writeToken(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
