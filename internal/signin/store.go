// Package signin lets Advisors sign in: agneta is Claude's OAuth authorization server and a client of
// identity-service (docs/adr/0003).
package signin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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
	// RefreshToken is the identity-service refresh token, used each time Claude refreshes.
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

// Store holds grants and agneta's tokens in Postgres, in the tables the sign-in migrations create
// (docs/adr/0004). Tokens, codes and states are kept only as hashes (hashToken), never as given out.
// Every request shares one Store, and so can every replica of agneta: a restart loses nothing.
//
// Every method takes the request's context and returns an error only when Postgres fails: it can't be reached,
// a query fails, or ctx ends. That error never means "unknown" or "refused", which is ok == false with a nil
// error, so callers answer it with a server error and never sign anyone out over it (docs/adr/0004). A method
// that returns an error has changed nothing: a token or code it was asked to spend is still there. The one
// exception is IssueTokens' errNoGrant, which means refused, not failed; callers tell it apart with errors.Is.
type Store struct{}

// NewStore returns a store that keeps its data in pool's database. It doesn't touch the database: the tables
// come from the migrations applied at startup (PCR 0008), and the first failure shows on the first call.
func NewStore(pool *pgxpool.Pool) *Store {
	panic("not implemented")
}

// AddGrant stores g under a new random ID and returns that ID.
func (s *Store) AddGrant(ctx context.Context, g Grant) (grantID string, err error) {
	panic("not implemented")
}

// IssueTokens gives out a new access and refresh token for the grant, valid from now.
// It returns errNoGrant, and gives out nothing, if the grant doesn't exist or has been deleted.
func (s *Store) IssueTokens(ctx context.Context, grantID string, now time.Time) (access, refresh string, err error) {
	panic("not implemented")
}

// LookupAccess returns the grant ID behind an access token, with ok true, if the token is known, not expired at
// now, and its grant still exists.
func (s *Store) LookupAccess(ctx context.Context, access string, now time.Time) (grantID string, ok bool, err error) {
	panic("not implemented")
}

// TakeRefresh returns the grant ID behind a refresh token, under the same conditions as LookupAccess, and
// removes the token. A token is spent once presented, valid or not, so two calls with the same token never both
// get ok, even from two requests or two replicas at once.
func (s *Store) TakeRefresh(ctx context.Context, refresh string, now time.Time) (grantID string, ok bool, err error) {
	panic("not implemented")
}

// PeekRefresh returns the grant behind a refresh token, under the same conditions as TakeRefresh, without
// spending the token. The refresh asks identity-service first and spends the token only if that works, so an
// identity-service hiccup doesn't cost the Advisor their connection.
func (s *Store) PeekRefresh(ctx context.Context, refresh string, now time.Time) (grantID string, g Grant, ok bool, err error) {
	panic("not implemented")
}

// SetIdentityRefresh replaces the grant's identity-service refresh token with the new one identity-service
// gave on refresh. It does nothing, and returns nil, if the grant is gone.
func (s *Store) SetIdentityRefresh(ctx context.Context, grantID, token string) error {
	panic("not implemented")
}

// Grant returns the grant with this ID, with ok true, if it still exists.
func (s *Store) Grant(ctx context.Context, grantID string) (g Grant, ok bool, err error) {
	panic("not implemented")
}

// DeleteGrant ends a grant: every access token, refresh token and code issued for it stops working at once.
// Deleting a grant that is already gone does nothing and returns nil.
func (s *Store) DeleteGrant(ctx context.Context, grantID string) error {
	panic("not implemented")
}

// AddCode gives out a new one-time authorization code for the grant, valid for codeLifetime from now,
// and remembers the PKCE challenge and redirect URI that came with Claude's request.
func (s *Store) AddCode(ctx context.Context, grantID, challenge, redirectURI string, now time.Time) (raw string, err error) {
	panic("not implemented")
}

// TakeCode returns what a code points to, with ok true, if the code is known, not expired at now, and its grant
// still exists, and removes the code: an authorization code works only once, valid or not.
func (s *Store) TakeCode(ctx context.Context, raw string, now time.Time) (c code, ok bool, err error) {
	panic("not implemented")
}

// AddPending remembers Claude's request until the Advisor is back from identity-service, valid for
// pendingLifetime from now, and returns the random state to send there. p.expires is ignored.
func (s *Store) AddPending(ctx context.Context, p pending, now time.Time) (state string, err error) {
	panic("not implemented")
}

// TakePending returns the request behind a state, with ok true, if it's known and not expired at now, and
// removes it: each sign-in finishes once.
func (s *Store) TakePending(ctx context.Context, state string, now time.Time) (p pending, ok bool, err error) {
	panic("not implemented")
}

// hashToken returns the SHA-256 of a raw token as hex: the key it's stored under.
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
