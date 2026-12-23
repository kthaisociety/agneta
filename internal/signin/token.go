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

// tradeCode turns a one-time code into tokens, if whoever sends it also proves they started the sign-in. A code
// is spent once presented, even when the redirect_uri or the PKCE verifier then doesn't match (docs/adr/0005).
func (sv *Service) tradeCode(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	var c code
	var ok, matches bool
	var access, refresh string
	err := sv.store.inTx(r.Context(), func(tx *Store) error {
		var err error
		if c, ok, err = tx.TakeCode(r.Context(), f.Get("code"), time.Now()); err != nil || !ok {
			return err
		}
		matches = f.Get("redirect_uri") == c.redirectURI && verifyPKCE(f.Get("code_verifier"), c.challenge)
		if !matches {
			return nil
		}
		access, refresh, err = tx.IssueTokens(r.Context(), c.grantID, time.Now())
		return err
	})
	switch {
	case sv.answeredFailure(w, r, err):
	case !ok:
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The code is unknown, expired or already used.")
	case !matches:
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The redirect_uri or the PKCE code_verifier doesn't match.")
	default:
		writeTokens(w, access, refresh)
	}
}

// refresh gives a fresh pair of tokens, if identity-service still lets the person in. Revoked means the
// grant ends; any other identity-service failure keeps the refresh token, so Claude can simply try again. Of two
// parallel refreshes with the same token, the first to spend it wins and the other is refused (docs/adr/0005,
// docs/adr/0006).
func (sv *Service) refresh(w http.ResponseWriter, r *http.Request) {
	old := r.PostForm.Get("refresh_token")
	grantID, g, ok, err := sv.store.PeekRefresh(r.Context(), old, time.Now())
	if err != nil {
		sv.storageError(w, r, err)
		return
	}
	if !ok {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The refresh token is unknown, expired or already used.")
		return
	}

	newIdentityToken, err := sv.identity.Refresh(r.Context(), g.RefreshToken)
	if errors.Is(err, ErrRevoked) {
		if err := sv.store.DeleteGrant(r.Context(), grantID); err != nil {
			sv.storageError(w, r, err)
			return
		}
		tokenError(w, http.StatusBadRequest, "invalid_grant", "Access has been revoked. Connect again.")
		return
	}
	if err != nil {
		tokenError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Sign-in is unavailable. Try again.")
		return
	}

	var access, refresh string
	err = sv.store.inTx(r.Context(), func(tx *Store) error {
		var err error
		if _, ok, err = tx.TakeRefresh(r.Context(), old, time.Now()); err != nil || !ok {
			return err
		}
		if err = tx.SetIdentityRefresh(r.Context(), grantID, newIdentityToken); err != nil {
			return err
		}
		access, refresh, err = tx.IssueTokens(r.Context(), grantID, time.Now())
		return err
	})
	switch {
	case sv.answeredFailure(w, r, err):
	case !ok:
		tokenError(w, http.StatusBadRequest, "invalid_grant", "The refresh token was already used.")
	default:
		writeTokens(w, access, refresh)
	}
}

// writeTokens answers with a fresh access and refresh token.
func writeTokens(w http.ResponseWriter, access, refresh string) {
	writeToken(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(accessLifetime.Seconds()),
		"refresh_token": refresh,
	})
}

// answeredFailure answers a token request whose spend-and-issue transaction returned err, and reports whether it
// did: invalid_grant when the grant ended meanwhile (errNoGrant), a server error when Postgres failed, and
// nothing, returning false, when err is nil.
func (sv *Service) answeredFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, errNoGrant):
		tokenError(w, http.StatusBadRequest, "invalid_grant", "Access has ended. Connect again.")
	case err != nil:
		sv.storageError(w, r, err)
	default:
		return false
	}
	return true
}

// storageError logs err and answers a token request when Postgres failed: a server error, never invalid_grant,
// so Claude keeps its code or refresh token and tries again.
func (sv *Service) storageError(w http.ResponseWriter, r *http.Request, err error) {
	sv.storageFailed(r, err)
	tokenError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Sign-in storage is unavailable. Try again.")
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
