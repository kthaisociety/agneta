package mcpserver

// Acceptance tests for #17, the MCP side: a failed author lookup is "try again later", never "your sign-in has
// ended".

import (
	"context"
	"encoding/json"
	"errors"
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

// accLookupFails stands in for an author lookup while Postgres is down.
func accLookupFails(context.Context, string) (signin.Grant, bool, error) {
	return signin.Grant{}, false, errors.New("postgres is down")
}

// accSubmit runs submit_report with the example report for grant-ada, with authors and save, and returns the
// result and whether save was called.
func accSubmit(t *testing.T, authors Authors) (result *mcp.CallToolResult, saved bool) {
	t.Helper()
	example, err := os.ReadFile("../interview/example.json")
	if err != nil {
		t.Fatalf("read the example report: %v", err)
	}
	req := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(example)},
		Extra:  &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: "grant-ada"}},
	}
	save := func(context.Context, interview.Report) (int64, error) { saved = true; return 1, nil }
	result, err = submitReport(slog.New(slog.NewTextHandler(io.Discard, nil)), authors, save)(context.Background(), req)
	if err != nil {
		t.Fatalf("submit_report: %v", err)
	}
	return result, saved
}

// TestAcceptanceFailedAuthorLookupSaysTryAgainLater checks that a failed author lookup is a tool error telling
// the agent to call again later.
func TestAcceptanceFailedAuthorLookupSaysTryAgainLater(t *testing.T) {
	r, _ := accSubmit(t, accLookupFails)
	if !r.IsError || !strings.Contains(text(r), "again later") {
		t.Errorf("result = %v %q, want a tool error saying to call again later", r.IsError, text(r))
	}
}

// TestAcceptanceFailedAuthorLookupKeepsTheSignIn checks that a failed author lookup never tells the Advisor
// their sign-in has ended or to reconnect.
func TestAcceptanceFailedAuthorLookupKeepsTheSignIn(t *testing.T) {
	r, _ := accSubmit(t, accLookupFails)
	for _, wrong := range []string{"reconnect", "has ended"} {
		if strings.Contains(text(r), wrong) {
			t.Errorf("result %q says %q: a failed lookup must not look like an ended sign-in", text(r), wrong)
		}
	}
}

// TestAcceptanceFailedAuthorLookupStoresNothing checks that a report is not saved when its author can't be found.
func TestAcceptanceFailedAuthorLookupStoresNothing(t *testing.T) {
	if _, saved := accSubmit(t, accLookupFails); saved {
		t.Error("the report was saved although its author lookup failed")
	}
}
