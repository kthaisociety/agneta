package signin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// Service is agneta's sign-in: the discovery documents Claude reads, the sign-in pages, and the token check
// on /mcp.
type Service struct {
	logger        *slog.Logger
	publicURL     string
	store         *Store
	identity      Identity
	allowedDomain string
}

// New returns the sign-in service for agneta running at publicURL, e.g. https://agneta-staging.kthais.com.
// It keeps every sign-in in pool's database (docs/adr/0004), so a new Service on the same database, after a
// restart or on another replica, honours every token and code the old one gave out. identity is who checks who
// the Advisor is; only emails in allowedDomain may sign in.
//
// Whenever Postgres fails, the request that needed it gets a server error (5xx) and nothing is spent: no token,
// code or sign-in in progress is used up, and no grant ends. Postgres failing never signs anyone out. The
// failure itself goes to logger, never to the client.
func New(logger *slog.Logger, publicURL string, pool *pgxpool.Pool, identity Identity, allowedDomain string) *Service {
	return &Service{logger: logger, publicURL: publicURL, store: NewStore(pool), identity: identity,
		allowedDomain: allowedDomain}
}

// storageFailed logs err, a Postgres failure behind a request that is answered with a server error.
func (sv *Service) storageFailed(r *http.Request, err error) {
	sv.logger.Error("sign-in storage failed", "path", r.URL.Path, "err", err)
}

// errUnavailable is what verify returns when Postgres failed. Any error but auth.ErrInvalidToken makes the SDK
// answer 500, never 401, so Claude keeps its token (docs/adr/0004). It says nothing about the failure itself,
// since the SDK sends a verifier's error text to the client.
var errUnavailable = errors.New("sign-in storage is unavailable; try again later")

// unavailable logs err and answers a browser request that needed Postgres when Postgres failed: a server error,
// so nobody is told their sign-in has ended.
func (sv *Service) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	sv.storageFailed(r, err)
	http.Error(w, "agneta can't reach its database right now. Try again in a minute.", http.StatusServiceUnavailable)
}

// Register adds the sign-in routes to mux.
func (sv *Service) Register(mux *http.ServeMux) {
	// /mcp signs in through agneta. Claude tries the path-suffixed URL first, then the plain one.
	resource := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               sv.publicURL + "/mcp",
		AuthorizationServers:   []string{sv.publicURL},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "agneta",
	})
	mux.Handle("/.well-known/oauth-protected-resource", resource)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", resource)

	mux.HandleFunc("GET /.well-known/oauth-authorization-server", sv.serveAuthServerMetadata)
	mux.HandleFunc("GET /oauth/authorize", sv.serveAuthorize)
	mux.HandleFunc("GET /auth/callback", sv.serveCallback)
	mux.HandleFunc("POST /oauth/token", sv.serveToken)
}

// Where to sign in and how. The two last fields make
// Claude use its published client ID instead of trying to register itself.
func (sv *Service) serveAuthServerMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                sv.publicURL,
		"authorization_endpoint":                sv.publicURL + "/oauth/authorize",
		"token_endpoint":                        sv.publicURL + "/oauth/token",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"client_id_metadata_document_supported": true,
	})
}

// Protect wraps next, the MCP handler, so that it only runs for a request with a valid agneta access token.
// Anything else gets 401 and a WWW-Authenticate header pointing Claude at the protected-resource metadata.
func (sv *Service) Protect(next http.Handler) http.Handler {
	requireToken := auth.RequireBearerToken(sv.verify, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: sv.publicURL + "/.well-known/oauth-protected-resource/mcp",
		// verify returns no Expiration: LookupAccess already refuses an expired token.
		AllowMissingExpiration: true,
	})
	return requireToken(next)
}

// verify is the auth.TokenVerifier the SDK calls with the bearer token of every /mcp request.
// A valid token gives TokenInfo with UserID set to its grant ID; anything else is auth.ErrInvalidToken.
func (sv *Service) verify(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
	grantID, ok, err := sv.store.LookupAccess(ctx, token, time.Now())
	switch {
	case err != nil:
		sv.storageFailed(r, err)
		return nil, errUnavailable
	case !ok:
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{UserID: grantID}, nil
}

// Author returns who is behind a grant, with ok true: the person who signed in. ok is false, with a nil error,
// once the grant has ended. An error means Postgres failed, never that the grant has ended. Reports take their
// author from here, never from the report itself. Never return it from a tool, an API or a prompt (AGENTS.md).
func (sv *Service) Author(ctx context.Context, grantID string) (author Grant, ok bool, err error) {
	return sv.store.Grant(ctx, grantID)
}
