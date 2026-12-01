// Package signin lets Advisors sign in: agneta is Claude's OAuth authorization server and a client of
// identity-service (docs/adr/0003).
package signin

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// How long agneta's tokens stay valid. Claude refreshes the access token about once an hour.
const (
	accessLifetime  = time.Hour
	refreshLifetime = 30 * 24 * time.Hour
	// codeLifetime is how long Claude has to trade an authorization code for tokens; it does so at once.
	codeLifetime = time.Minute
	// pendingLifetime is how long the Advisor has to finish signing in at identity-service.
	pendingLifetime = 10 * time.Minute
)

// errNoGrant is returned when tokens are asked for a grant the store doesn't have.
var errNoGrant = errors.New("no such grant")

// Grant is one Advisor's sign-in, who they are at identity-service.
type Grant struct {
	// Subject: Advisor's user ID at identity-service.
	Subject string
	Email   string
	// RefreshToken is the identity-service refresh token, used each time Claude refreshes (step 9).
	RefreshToken string
}

// token is what a stored access or refresh token points to.
type token struct {
	grantID string
	expires time.Time
}

// code is what a one-time authorization code points to: the grant it's for, and what Claude must prove
// when it trades the code at /oauth/token.
type code struct {
	grantID string
	// challenge is Claude's PKCE code_challenge: the S256 hash of a secret only Claude knows.
	challenge string
	// redirectURI is where the code was sent; the trade must name the same one.
	redirectURI string
	expires     time.Time
}

// pending is Claude's sign-in request, remembered while the Advisor's browser is away at identity-service.
// It's found again by the state agneta passed to identity-service.
type pending struct {
	// claudeState is Claude's own state value, handed back to Claude unchanged with the code.
	claudeState string
	challenge   string
	redirectURI string
	expires     time.Time
}

// Store holds grants and agneta's tokens. Tokens are kept only as hashes (hashToken), never as given out.
// Each HTTP request runs in its own goroutine, and they all share one Store.
// In memory, a restart disconnects every Advisor; move to Postgres together with report storage.
type Store struct {
	mu      sync.Mutex
	grants  map[string]Grant   // grant ID → grant
	access  map[string]token   // hashToken(access token) → token
	refresh map[string]token   // hashToken(refresh token) → token
	codes   map[string]code    // hashToken(authorization code) → code
	pending map[string]pending // hashToken(state sent to identity-service) → pending
}

// NewStore returns an empty store, ready to use.
func NewStore() *Store {
	return &Store{
		grants:  make(map[string]Grant),
		access:  make(map[string]token),
		refresh: make(map[string]token),
		codes:   make(map[string]code),
		pending: make(map[string]pending),
	}
}

// AddGrant stores g under a new random ID and returns that ID.
func (s *Store) AddGrant(g Grant) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	grantID := rand.Text()
	s.grants[grantID] = g
	return grantID
}

// IssueTokens gives out a new access and refresh token for the grant, valid from now.
// It returns errNoGrant if the grant doesn't exist.
func (s *Store) IssueTokens(grantID string, now time.Time) (access, refresh string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.grants[grantID]; !ok {
		return "", "", errNoGrant
	}

	access = rand.Text()
	refresh = rand.Text()

	s.access[hashToken(access)] = token{grantID: grantID, expires: now.Add(accessLifetime)}
	s.refresh[hashToken(refresh)] = token{grantID: grantID, expires: now.Add(refreshLifetime)}
	return access, refresh, nil
}

// LookupAccess returns the grant ID behind an access token, if the token is known, not expired at now,
// and its grant still exists.
func (s *Store) LookupAccess(access string, now time.Time) (grantID string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	accessToken, found := s.access[hashToken(access)]
	if !found {
		return "", false
	}
	if now.After(accessToken.expires) {
		return "", false
	}
	if _, found := s.grants[accessToken.grantID]; !found {
		return "", false
	}

	return accessToken.grantID, true
}

// TakeRefresh returns the grant ID behind a refresh token, under the same conditions as LookupAccess, and removes the token.
func (s *Store) TakeRefresh(refresh string, now time.Time) (grantID string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := hashToken(refresh)
	refreshToken, found := s.refresh[key]
	if !found {
		return "", false
	}
	// Remove it before any other check: a refresh token is spent once it's presented, valid or not.
	delete(s.refresh, key)

	if now.After(refreshToken.expires) {
		return "", false
	}
	if _, found := s.grants[refreshToken.grantID]; !found {
		return "", false
	}
	return refreshToken.grantID, true
}

// PeekRefresh returns the grant behind a refresh token, under the same conditions as TakeRefresh, without
// spending the token. The refresh asks identity-service first and spends the token only if that works, so an
// identity-service hiccup doesn't cost the Advisor their connection.
func (s *Store) PeekRefresh(refresh string, now time.Time) (grantID string, g Grant, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	refreshToken, found := s.refresh[hashToken(refresh)]
	if !found || now.After(refreshToken.expires) {
		return "", Grant{}, false
	}
	g, found = s.grants[refreshToken.grantID]
	if !found {
		return "", Grant{}, false
	}
	return refreshToken.grantID, g, true
}

// SetIdentityRefresh replaces the grant's identity-service refresh token with the new one identity-service
// gave on refresh. It does nothing if the grant is gone.
func (s *Store) SetIdentityRefresh(grantID, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g, found := s.grants[grantID]; found {
		g.RefreshToken = token
		s.grants[grantID] = g
	}
}

// Grant returns the grant with this ID, if it still exists.
func (s *Store) Grant(grantID string) (Grant, bool) {
	// TODO(step G): lock, look grantID up in s.grants with "comma ok", return what you found.
	s.mu.Lock()
	defer s.mu.Unlock()

	grant, ok := s.grants[grantID]
	if !ok {
		return Grant{}, false
	}

	return grant, true
}

// DeleteGrant removes a grant. Its tokens stop working because the lookups check that the grant exists.
func (s *Store) DeleteGrant(grantID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.grants, grantID)
}

// AddCode gives out a new one-time authorization code for the grant, valid for codeLifetime from now,
// and remembers the PKCE challenge and redirect URI that came with Claude's request.
func (s *Store) AddCode(grantID, challenge, redirectURI string, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw := rand.Text()
	s.codes[hashToken(raw)] = code{
		grantID:     grantID,
		challenge:   challenge,
		redirectURI: redirectURI,
		expires:     now.Add(codeLifetime),
	}

	return raw
}

// TakeCode returns what a code points to, if the code is known, not expired at now, and its grant still
// exists, and removes the code: an authorization code works only once.
func (s *Store) TakeCode(raw string, now time.Time) (c code, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := hashToken(raw)
	c, found := s.codes[key] // on its own line, so c is still there after the if
	if !found {
		return code{}, false
	}
	delete(s.codes, key) // spent once presented, valid or not

	if now.After(c.expires) {
		return code{}, false
	}
	if _, found := s.grants[c.grantID]; !found {
		return code{}, false
	}
	return c, true
}

// AddPending remembers Claude's request until the Advisor is back from identity-service, and returns the
// random state to send there.
func (s *Store) AddPending(p pending, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := rand.Text()
	p.expires = now.Add(pendingLifetime)
	s.pending[hashToken(state)] = p
	return state
}

// TakePending returns the request behind a state, if it's known and not expired at now, and removes it:
// each sign-in finishes once.
func (s *Store) TakePending(state string, now time.Time) (pending, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := hashToken(state)
	p, found := s.pending[key]
	if !found {
		return pending{}, false
	}
	delete(s.pending, key)
	if now.After(p.expires) {
		return pending{}, false
	}
	return p, true
}

// hashToken returns the SHA-256 of a raw token as hex: the key it's stored under.
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
