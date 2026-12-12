package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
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

// call runs submit_report directly, with the example report, as the token check would hand it over:
// grantID in TokenInfo ("" for no token info at all).
func call(t *testing.T, authors Authors, grantID string) *mcp.CallToolResult {
	t.Helper()
	example, err := os.ReadFile("../interview/example.json")
	if err != nil {
		t.Fatalf("read the example report: %v", err)
	}
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(example)}}
	if grantID != "" {
		req.Extra = &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: grantID}}
	}
	result, err := submitReport(slog.New(slog.NewTextHandler(io.Discard, nil)), authors, saveNothing)(context.Background(), req)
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
	r := call(t, ada, "grant-ada")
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
	r := call(t, ada, "grant-revoked")
	if !r.IsError || !strings.Contains(text(r), "reconnect") {
		t.Errorf("result = %v %q, want an error asking to reconnect", r.IsError, text(r))
	}
}

// TestSubmitReportWithSignInOff checks that with sign-in off (no authors, no token info) reports still go
// through, as before.
func TestSubmitReportWithSignInOff(t *testing.T) {
	if r := call(t, nil, ""); r.IsError {
		t.Errorf("result is an error: %s", text(r))
	}
}
