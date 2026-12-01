package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serve runs the whole service with getenv, exactly as main does, until the test ends. It returns once the
// service answers on base.
func serve(t *testing.T, getenv func(string) string, base string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var stderr bytes.Buffer
	exited := make(chan int, 1) // run's exit code arrives here when the service stops

	go func() { exited <- run(ctx, getenv, &stderr) }() // run blocks until the service stops

	t.Cleanup(func() {
		cancel()                         // like pressing Ctrl-C: the service shuts down and run returns
		if code := <-exited; code != 0 { // waits until run has returned
			t.Errorf("the service exited with %d:\n%s", code, stderr.String())
		}
	})
	waitUntilUp(t, base)
}

// waitUntilUp polls /health until the service answers, failing after 5 seconds.
func waitUntilUp(t *testing.T, base string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get(base + "/health"); err == nil {
			resp.Body.Close()
			return
		}
	}
	t.Fatal("the service didn't answer /health within 5 seconds")
}

// freePort returns a TCP port nothing is listening on right now.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

// browser follows no redirects, so every hop of the sign-in can be checked.
var browser = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// getJSON fetches u and decodes its JSON body.
func getJSON(t *testing.T, u string) map[string]any {
	t.Helper()
	resp, err := browser.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	return doc
}

// redirect GETs u and returns where it redirects to, resolved against u, failing unless it is a 302.
func redirect(t *testing.T, u string) *url.URL {
	t.Helper()
	resp, err := browser.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("GET %s: status %d, want a 302 redirect", u, resp.StatusCode)
	}
	next, err := resp.Request.URL.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("GET %s: bad Location: %v", u, err)
	}
	return next
}

// bearer sends every request with Authorization: Bearer token, as Claude does once it has a token.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// TestSignInEndToEnd runs agneta with the fake identity-service and walks the whole sign-in as Claude and a
// browser would: 401, discovery, authorize, the fake sign-in page, callback, token, then both MCP tools.
func TestSignInEndToEnd(t *testing.T) {
	port := freePort(t)
	base := "http://127.0.0.1:" + port
	env := map[string]string{
		"HOST": "127.0.0.1", "PORT": port, "PUBLIC_URL": base,
		"AUTH_DISABLED": "false", "IDENTITY_FAKE": "true", "AUTH_ALLOWED_EMAIL_DOMAIN": "example.com",
	}
	serve(t, func(name string) string { return env[name] }, base)

	// 1. Claude calls /mcp without a token, and is told where to read how to sign in.
	resp, err := http.Post(base+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST /mcp: %v", err)
	}
	resp.Body.Close()
	m := regexp.MustCompile(`resource_metadata="([^"]+)"`).FindStringSubmatch(resp.Header.Get("WWW-Authenticate"))
	if resp.StatusCode != http.StatusUnauthorized || m == nil {
		t.Fatalf("POST /mcp: status %d, WWW-Authenticate %q; want 401 with resource_metadata", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// 2. Discovery: the protected resource names the authorization server, which names its endpoints.
	issuer := getJSON(t, m[1])["authorization_servers"].([]any)[0].(string)
	meta := getJSON(t, issuer+"/.well-known/oauth-authorization-server")
	authorizeURL, tokenURL := meta["authorization_endpoint"].(string), meta["token_endpoint"].(string)

	// 3. Claude makes a PKCE secret and sends the browser to authorize with only its hash.
	verifier := "end-to-end-test-verifier-that-only-claude-knows-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	toIdentity := redirect(t, authorizeURL+"?"+url.Values{
		"response_type": {"code"}, "client_id": {"https://claude.ai/oauth/mcp-oauth-client-metadata"},
		"redirect_uri": {"https://claude.ai/api/mcp/auth_callback"}, "state": {"claude-state"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {base + "/mcp"},
	}.Encode())

	// 4. The fake sign-in page: Ada clicks her own link.
	page, err := browser.Get(toIdentity.String())
	if err != nil {
		t.Fatalf("GET the sign-in page: %v", err)
	}
	var body bytes.Buffer
	body.ReadFrom(page.Body)
	page.Body.Close()
	link := regexp.MustCompile(`href="([^"]*fake-code-ada[^"]*)"`).FindStringSubmatch(body.String())
	if link == nil {
		t.Fatalf("the sign-in page has no link for Ada:\n%s", body.String())
	}
	callback, _ := toIdentity.Parse(html.UnescapeString(link[1]))

	// 5. The callback sends the browser back to Claude with a one-time code and Claude's own state.
	back := redirect(t, callback.String())
	if back.Host != "claude.ai" || back.Query().Get("state") != "claude-state" || back.Query().Get("code") == "" {
		t.Fatalf("callback redirected to %s, want claude.ai with a code and state=claude-state", back)
	}

	// 6. Claude's server trades the code and the secret for tokens.
	tokenResp, err := http.PostForm(tokenURL, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {"https://claude.ai/oauth/mcp-oauth-client-metadata"},
		"code": {back.Query().Get("code")}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
		"code_verifier": {verifier},
	})
	if err != nil {
		t.Fatalf("POST token: %v", err)
	}
	var tokens map[string]any
	json.NewDecoder(tokenResp.Body).Decode(&tokens)
	tokenResp.Body.Close()
	access, _ := tokens["access_token"].(string)
	if tokenResp.StatusCode != http.StatusOK || access == "" {
		t.Fatalf("POST token: status %d, %v; want 200 with an access token", tokenResp.StatusCode, tokens)
	}

	// 7. With the token, Claude connects over MCP and calls both tools.
	client := mcp.NewClient(&mcp.Implementation{Name: "end-to-end", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: base + "/mcp", HTTPClient: &http.Client{Transport: bearer(access)},
	}, nil)
	if err != nil {
		t.Fatalf("connect to /mcp with the token: %v", err)
	}
	defer session.Close()

	check, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "check_access"})
	if err != nil || check.IsError || check.Content[0].(*mcp.TextContent).Text != `{"authorized":true}` {
		t.Fatalf("check_access: %v %+v, want {\"authorized\":true}", err, check)
	}
	report, err := os.ReadFile("../../internal/interview/example.json")
	if err != nil {
		t.Fatalf("read the example report: %v", err)
	}
	submit, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "submit_report", Arguments: json.RawMessage(report)})
	if err != nil || submit.IsError {
		t.Fatalf("submit_report: %v %+v, want it accepted", err, submit)
	}
}
