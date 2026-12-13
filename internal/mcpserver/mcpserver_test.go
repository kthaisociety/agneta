package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kthaisociety/agneta/internal/interview"
	"github.com/kthaisociety/agneta/internal/signin"
)

// ada is the only grant the test authors know.
func ada(_ context.Context, grantID string) (signin.Grant, bool, error) {
	if grantID == "grant-ada" {
		return signin.Grant{Subject: "fake-ada", Email: "ada@example.com"}, true, nil
	}
	return signin.Grant{}, false, nil
}

// saveNothing stands in for Postgres: it stores nothing and reports id 1.
func saveNothing(context.Context, interview.Report) (int64, error) { return 1, nil }

// lookupFails stands in for an author lookup while Postgres is down.
func lookupFails(context.Context, string) (signin.Grant, bool, error) {
	return signin.Grant{}, false, errors.New("postgres is down")
}

// bearer sends every request with Authorization: Bearer token, as Claude does once signed in.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// grantIsToken stands in for signin.Service's token check: every token is valid, and is the caller's grant ID.
func grantIsToken(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	return &auth.TokenInfo{UserID: token}, nil
}

// call submits the example report over MCP to Handler with authors and save. With grantID set, the request is signed in
// as that grant, behind a token check as in agneta; "" sends no token and has no token check, as with sign-in off.
func call(t *testing.T, authors Authors, save SaveFunc, grantID string) *mcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	example, err := os.ReadFile("../interview/example.json")
	if err != nil {
		t.Fatalf("read the example report: %v", err)
	}
	h := Handler(slog.New(slog.NewTextHandler(io.Discard, nil)), authors, save)
	client := http.DefaultClient
	if grantID != "" {
		h = auth.RequireBearerToken(grantIsToken, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
		client = &http.Client{Transport: bearer(grantID)}
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "mcpserver-test", Version: "0"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: client}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: SubmitReport, Arguments: json.RawMessage(example)})
	if err != nil {
		t.Fatalf("submit_report: %v", err)
	}
	return result
}

// text is the result's text.
func text(r *mcp.CallToolResult) string { return r.Content[0].(*mcp.TextContent).Text }

// TestSubmitReportFindsTheAuthorButNeverReturnsIt checks a signed-in submission: accepted, and the author
// appears nowhere in the result.
func TestSubmitReportFindsTheAuthorButNeverReturnsIt(t *testing.T) {
	r := call(t, ada, saveNothing, "grant-ada")
	if r.IsError {
		t.Fatalf("result is an error: %s", text(r))
	}
	for _, leak := range []string{"ada@example.com", "fake-ada", "grant-ada"} {
		if strings.Contains(text(r), leak) {
			t.Errorf("result %s contains %q: the author must never be returned", text(r), leak)
		}
	}
}

// TestSubmitReportRefusesAnEndedGrant checks that a submission whose grant is gone is refused with a
// message telling the Advisor to reconnect.
func TestSubmitReportRefusesAnEndedGrant(t *testing.T) {
	r := call(t, ada, saveNothing, "grant-revoked")
	if !r.IsError || !strings.Contains(text(r), "reconnect") {
		t.Errorf("result = %v %q, want an error asking to reconnect", r.IsError, text(r))
	}
}

// TestSubmitReportWithSignInOff checks that with sign-in off (no authors, no token info) reports still go
// through, as before.
func TestSubmitReportWithSignInOff(t *testing.T) {
	if r := call(t, nil, saveNothing, ""); r.IsError {
		t.Errorf("result is an error: %s", text(r))
	}
}

// TestSubmitReportWithAFailedAuthorLookupSaysTryAgainLater checks that a failed author lookup is a tool error
// telling the agent to call again later.
func TestSubmitReportWithAFailedAuthorLookupSaysTryAgainLater(t *testing.T) {
	r := call(t, lookupFails, saveNothing, "grant-ada")
	if !r.IsError || !strings.Contains(text(r), "again later") {
		t.Errorf("result = %v %q, want a tool error saying to call again later", r.IsError, text(r))
	}
}

// TestSubmitReportWithAFailedAuthorLookupKeepsTheSignIn checks that a failed author lookup never tells the
// Advisor their sign-in has ended or to reconnect.
func TestSubmitReportWithAFailedAuthorLookupKeepsTheSignIn(t *testing.T) {
	r := call(t, lookupFails, saveNothing, "grant-ada")
	for _, wrong := range []string{"reconnect", "has ended"} {
		if strings.Contains(text(r), wrong) {
			t.Errorf("result %q says %q: a failed lookup must not look like an ended sign-in", text(r), wrong)
		}
	}
}

// TestSubmitReportWithAFailedAuthorLookupStoresNothing checks that a report is not saved when its author can't
// be found.
func TestSubmitReportWithAFailedAuthorLookupStoresNothing(t *testing.T) {
	saved := false
	save := func(context.Context, interview.Report) (int64, error) { saved = true; return 1, nil }
	call(t, lookupFails, save, "grant-ada")
	if saved {
		t.Error("the report was saved although its author lookup failed")
	}
}
