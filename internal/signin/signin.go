package signin

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// Service is agneta's sign-in: the discovery documents Claude reads, the sign-in pages, and the token check
// on /mcp.
type Service struct {
	publicURL     string
	store         *Store
	identity      Identity
	allowedDomain string
}

// New returns the sign-in service for agneta running at publicURL, e.g. https://agneta-staging.kthais.com.
// identity is who checks who the Advisor is; only emails in allowedDomain may sign in.
func New(publicURL string, identity Identity, allowedDomain string) *Service {
	return &Service{publicURL: publicURL, store: NewStore(), identity: identity, allowedDomain: allowedDomain}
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
func (sv *Service) verify(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	// Ok → &auth.TokenInfo{UserID: grantID}, nil.
	if grantID, ok := sv.store.LookupAccess(token, time.Now()); !ok {
		return nil, auth.ErrInvalidToken
	} else {
		return &auth.TokenInfo{UserID: grantID}, nil
	}

}

// Author returns who is behind a grant: the person who signed in. Reports take their author from here, never
// from the report itself. Never return it from a tool, an API or a prompt (AGENTS.md).
func (sv *Service) Author(grantID string) (Grant, bool) {
	return sv.store.Grant(grantID)
}
