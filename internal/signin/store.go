// Package signin lets Advisors sign in: agneta is Claude's OAuth authorization server and a client of
// identity-service (docs/adr/0003).
package signin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
type Store struct {
	// db runs the queries: the pool, or one transaction in a Store from inTx.
	db querier
	// pool starts transactions; nil inside one.
	pool *pgxpool.Pool
}

// foreignKeyViolation is Postgres's SQLSTATE for a row that names a missing row in another table.
const foreignKeyViolation = "23503"

// querier is what pgxpool.Pool and pgx.Tx share, so the methods run the same in or out of a transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// NewStore returns a store that keeps its data in pool's database. It doesn't touch the database: the tables
// come from the migrations applied at startup (PCR 0008), and the first failure shows on the first call.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{db: pool, pool: pool}
}

// inTx runs fn with a Store whose every call is in one transaction, committed if fn returns nil and rolled back
// otherwise: either everything fn did is kept, or nothing is spent.
func (s *Store) inTx(ctx context.Context, fn func(tx *Store) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return fn(&Store{db: tx})
	})
}

// AddGrant stores g under a new random ID and returns that ID.
func (s *Store) AddGrant(ctx context.Context, g Grant) (grantID string, err error) {
	grantID = rand.Text()
	_, err = s.db.Exec(ctx,
		`INSERT INTO sign_in_grants (id, subject, email, refresh_token) VALUES ($1, $2, $3, $4)`,
		grantID, g.Subject, g.Email, g.RefreshToken)
	if err != nil {
		return "", fmt.Errorf("add grant: %w", err)
	}
	return grantID, nil
}

// IssueTokens gives out a new access and refresh token for the grant, valid from now: both are stored, or
// neither is. It returns errNoGrant, and gives out nothing, if the grant doesn't exist or has been deleted.
func (s *Store) IssueTokens(ctx context.Context, grantID string, now time.Time) (access, refresh string, err error) {
	access, refresh = rand.Text(), rand.Text()
	_, err = s.db.Exec(ctx, `
		WITH a AS (
			INSERT INTO sign_in_access_tokens (hash, grant_id, expires_at) VALUES ($1, $3, $4)
		)
		INSERT INTO sign_in_refresh_tokens (hash, grant_id, expires_at) VALUES ($2, $3, $5)`,
		hashToken(access), hashToken(refresh), grantID, now.Add(accessLifetime), now.Add(refreshLifetime))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
		return "", "", errNoGrant
	}
	if err != nil {
		return "", "", fmt.Errorf("issue tokens: %w", err)
	}
	return access, refresh, nil
}

// LookupAccess returns the grant ID behind an access token, with ok true, if the token is known, not expired at
// now, and its grant still exists.
func (s *Store) LookupAccess(ctx context.Context, access string, now time.Time) (grantID string, ok bool, err error) {
	var expires time.Time
	err = s.db.QueryRow(ctx, `SELECT grant_id, expires_at FROM sign_in_access_tokens WHERE hash = $1`,
		hashToken(access)).Scan(&grantID, &expires)
	if ok, err = live(err, expires, now, "look up access token"); !ok {
		return "", false, err
	}
	return grantID, true, nil
}

// TakeRefresh returns the grant ID behind a refresh token, under the same conditions as LookupAccess, and
// removes the token. A token is spent once presented, valid or not, so two calls with the same token never both
// get ok, even from two requests or two replicas at once.
func (s *Store) TakeRefresh(ctx context.Context, refresh string, now time.Time) (grantID string, ok bool, err error) {
	var expires time.Time
	err = s.db.QueryRow(ctx, `DELETE FROM sign_in_refresh_tokens WHERE hash = $1 RETURNING grant_id, expires_at`,
		hashToken(refresh)).Scan(&grantID, &expires)
	if ok, err = live(err, expires, now, "take refresh token"); !ok {
		return "", false, err
	}
	return grantID, true, nil
}

// PeekRefresh returns the grant behind a refresh token, under the same conditions as TakeRefresh, without
// spending the token. The refresh asks identity-service first and spends the token only if that works, so an
// identity-service hiccup doesn't cost the Advisor their connection.
func (s *Store) PeekRefresh(ctx context.Context, refresh string, now time.Time) (grantID string, g Grant, ok bool, err error) {
	var expires time.Time
	err = s.db.QueryRow(ctx, `
		SELECT t.grant_id, t.expires_at, g.subject, g.email, g.refresh_token
		FROM sign_in_refresh_tokens t JOIN sign_in_grants g ON g.id = t.grant_id
		WHERE t.hash = $1`,
		hashToken(refresh)).Scan(&grantID, &expires, &g.Subject, &g.Email, &g.RefreshToken)
	if ok, err = live(err, expires, now, "peek refresh token"); !ok {
		return "", Grant{}, false, err
	}
	return grantID, g, true, nil
}

// SetIdentityRefresh replaces the grant's identity-service refresh token with the new one identity-service
// gave on refresh. It does nothing, and returns nil, if the grant is gone.
func (s *Store) SetIdentityRefresh(ctx context.Context, grantID, token string) error {
	if _, err := s.db.Exec(ctx, `UPDATE sign_in_grants SET refresh_token = $2 WHERE id = $1`, grantID, token); err != nil {
		return fmt.Errorf("set identity refresh token: %w", err)
	}
	return nil
}

// Grant returns the grant with this ID, with ok true, if it still exists.
func (s *Store) Grant(ctx context.Context, grantID string) (g Grant, ok bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT subject, email, refresh_token FROM sign_in_grants WHERE id = $1`, grantID).
		Scan(&g.Subject, &g.Email, &g.RefreshToken)
	if ok, err = found(err, "find grant"); !ok {
		return Grant{}, false, err
	}
	return g, true, nil
}

// DeleteGrant ends a grant: every access token, refresh token and code issued for it stops working at once.
// Deleting a grant that is already gone does nothing and returns nil.
func (s *Store) DeleteGrant(ctx context.Context, grantID string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM sign_in_grants WHERE id = $1`, grantID); err != nil {
		return fmt.Errorf("delete grant: %w", err)
	}
	return nil
}

// AddCode gives out a new one-time authorization code for the grant, valid for codeLifetime from now,
// and remembers the PKCE challenge and redirect URI that came with Claude's request.
func (s *Store) AddCode(ctx context.Context, grantID, challenge, redirectURI string, now time.Time) (raw string, err error) {
	raw = rand.Text()
	_, err = s.db.Exec(ctx, `
		INSERT INTO sign_in_codes (hash, grant_id, challenge, redirect_uri, expires_at) VALUES ($1, $2, $3, $4, $5)`,
		hashToken(raw), grantID, challenge, redirectURI, now.Add(codeLifetime))
	if err != nil {
		return "", fmt.Errorf("add code: %w", err)
	}
	return raw, nil
}

// TakeCode returns what a code points to, with ok true, if the code is known, not expired at now, and its grant
// still exists, and removes the code: an authorization code works only once, valid or not.
func (s *Store) TakeCode(ctx context.Context, raw string, now time.Time) (c code, ok bool, err error) {
	err = s.db.QueryRow(ctx, `
		DELETE FROM sign_in_codes WHERE hash = $1 RETURNING grant_id, challenge, redirect_uri, expires_at`,
		hashToken(raw)).Scan(&c.grantID, &c.challenge, &c.redirectURI, &c.expires)
	if ok, err = live(err, c.expires, now, "take code"); !ok {
		return code{}, false, err
	}
	return c, true, nil
}

// AddPending remembers Claude's request until the Advisor is back from identity-service, valid for
// pendingLifetime from now, and returns the random state to send there. p.expires is ignored.
func (s *Store) AddPending(ctx context.Context, p pending, now time.Time) (state string, err error) {
	state = rand.Text()
	_, err = s.db.Exec(ctx, `
		INSERT INTO sign_in_pending (hash, claude_state, challenge, redirect_uri, expires_at) VALUES ($1, $2, $3, $4, $5)`,
		hashToken(state), p.claudeState, p.challenge, p.redirectURI, now.Add(pendingLifetime))
	if err != nil {
		return "", fmt.Errorf("add sign-in in progress: %w", err)
	}
	return state, nil
}

// TakePending returns the request behind a state, with ok true, if it's known and not expired at now, and
// removes it: each sign-in finishes once.
func (s *Store) TakePending(ctx context.Context, state string, now time.Time) (p pending, ok bool, err error) {
	err = s.db.QueryRow(ctx, `
		DELETE FROM sign_in_pending WHERE hash = $1 RETURNING claude_state, challenge, redirect_uri, expires_at`,
		hashToken(state)).Scan(&p.claudeState, &p.challenge, &p.redirectURI, &p.expires)
	if ok, err = live(err, p.expires, now, "take sign-in in progress"); !ok {
		return pending{}, false, err
	}
	return p, true, nil
}

// peekPending returns the request behind a state under the same conditions as TakePending, without removing it.
func (s *Store) peekPending(ctx context.Context, state string, now time.Time) (p pending, ok bool, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT claude_state, challenge, redirect_uri, expires_at FROM sign_in_pending WHERE hash = $1`,
		hashToken(state)).Scan(&p.claudeState, &p.challenge, &p.redirectURI, &p.expires)
	if ok, err = live(err, p.expires, now, "peek sign-in in progress"); !ok {
		return pending{}, false, err
	}
	return p, true, nil
}

// found turns the error from scanning one row into ok and err: ok true when the row was there, ok false with a
// nil error when there was none, and an error, prefixed with what, when Postgres failed.
func found(scanErr error, what string) (ok bool, err error) {
	if errors.Is(scanErr, pgx.ErrNoRows) {
		return false, nil
	}
	if scanErr != nil {
		return false, fmt.Errorf("%s: %w", what, scanErr)
	}
	return true, nil
}

// live is found for a row that expires: ok is also false, with a nil error, once expires is before now.
func live(scanErr error, expires, now time.Time, what string) (ok bool, err error) {
	if ok, err = found(scanErr, what); !ok {
		return false, err
	}
	return !now.After(expires), nil
}

// hashToken returns the SHA-256 of a raw token as hex: the key it's stored under.
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
