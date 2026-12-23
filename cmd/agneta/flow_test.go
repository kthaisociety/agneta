package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kthaisociety/agneta/internal/config"
	"github.com/kthaisociety/agneta/internal/db"
	"github.com/kthaisociety/agneta/internal/interview"
	"github.com/kthaisociety/agneta/internal/mcpserver"
)

// quiet is a logger that discards everything.
var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// connect serves the service's handler with sign-in off and opens an MCP session to it, as a connector would.
// Sign-in is off here; signin_flow_test.go covers the sign-in. save stands in for Postgres.
func connect(t *testing.T, save mcpserver.SaveFunc) *mcp.ClientSession {
	t.Helper()
	service := httptest.NewServer(handler(config.Config{AuthDisabled: true}, quiet, nil, save))
	t.Cleanup(service.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "flow-test", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: service.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// submit calls submit_report with doc and returns the result's text and whether it is an error.
func submit(t *testing.T, session *mcp.ClientSession, doc []byte) (string, bool) {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "submit_report", Arguments: json.RawMessage(doc)})
	if err != nil {
		t.Fatalf("call submit_report: %v", err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("result has %d content items, want 1", len(result.Content))
	}
	return result.Content[0].(*mcp.TextContent).Text, result.IsError
}

// TestFlowListsSubmitReportWithTheEmbeddedSchema checks that the tool's input schema is schema.json unchanged.
func TestFlowListsSubmitReportWithTheEmbeddedSchema(t *testing.T) {
	tools, err := connect(t, saveNothing).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := make([]string, len(tools.Tools))
	for i, tool := range tools.Tools {
		names[i] = tool.Name
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"check_access", "submit_report"}) {
		t.Fatalf("tools = %v, want check_access and submit_report", names)
	}
	i := slices.IndexFunc(tools.Tools, func(tool *mcp.Tool) bool { return tool.Name == "submit_report" })
	if got, want := canonical(t, tools.Tools[i].InputSchema), canonical(t, json.RawMessage(interview.Schema())); !bytes.Equal(got, want) {
		t.Errorf("input schema differs from schema.json:\n got %s\nwant %s", got, want)
	}
}

// TestFlowCheckAccessSaysAuthorized checks that check_access answers {"authorized": true}.
func TestFlowCheckAccessSaysAuthorized(t *testing.T) {
	result, err := connect(t, saveNothing).CallTool(context.Background(), &mcp.CallToolParams{Name: "check_access"})
	if err != nil {
		t.Fatalf("call check_access: %v", err)
	}
	if result.IsError || len(result.Content) != 1 {
		t.Fatalf("result = %+v, want one non-error content item", result)
	}
	if got := result.Content[0].(*mcp.TextContent).Text; got != `{"authorized":true}` {
		t.Errorf("text = %s, want {\"authorized\":true}", got)
	}
}

// TestFlowAcceptsAValidReport checks that the example report is accepted, counted and stored.
func TestFlowAcceptsAValidReport(t *testing.T) {
	doc, err := os.ReadFile("../../internal/interview/example.json")
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	text, isError := submit(t, connect(t, saveNothing), doc)
	if isError || text != `{"accepted":true,"stored":true,"record_count":3}` {
		t.Errorf("result = %s (error %v)", text, isError)
	}
}

// TestFlowNamesEveryProblemWithAnInvalidReport checks that an invalid report is a tool error naming each bad field.
func TestFlowNamesEveryProblemWithAnInvalidReport(t *testing.T) {
	text, isError := submit(t, connect(t, saveNothing), []byte(`{"name": " ", "date": "2026-02-30", "role": "CEO",
		"segments": [{"question": "q", "answer": ""}], "author": "x"}`))
	if !isError {
		t.Fatalf("invalid report accepted: %s", text)
	}
	for _, path := range []string{"'/name'", "'/date'", "'/role'", "'/segments/0/answer'", "'author'"} {
		if !strings.Contains(text, path) {
			t.Errorf("error does not name %s:\n%s", path, text)
		}
	}
}

// TestFlowReportsAFailedSaveWithoutItsDetails checks that a valid report that can't be stored is a tool error
// that says so, without the database error
func TestFlowReportsAFailedSaveWithoutItsDetails(t *testing.T) {
	doc, err := os.ReadFile("../../internal/interview/example.json")
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	text, isError := submit(t, connect(t, saveFails), doc)
	if !isError {
		t.Fatalf("failed save answered as success: %s", text)
	}
	if !strings.Contains(text, "could not store") {
		t.Errorf("error %q does not say the report wasn't stored", text)
	}
	if strings.Contains(text, "db.internal") {
		t.Errorf("error shows the database's error to the agent: %q", text)
	}
}

// canonical re-encodes a JSON value so two schemas compare regardless of formatting.
func canonical(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out, _ := json.Marshal(parsed)
	return out
}

// saveNothing stands in for Postgres: it accepts every report and stores none.
func saveNothing(context.Context, interview.Report) (int64, error) {
	return 1, nil
}

// saveBadText stands in for Postgres refusing the report's text.
func saveBadText(context.Context, interview.Report) (int64, error) {
	return 0, fmt.Errorf("insert report: %w", db.ErrBadText)
}

// saveFails stands in for a Postgres that is down. Stores nothing and returns an error
func saveFails(context.Context, interview.Report) (int64, error) {
	return 0, errors.New("connection refused to db.internal:5432")
}

// TestFlowAsksToFixTextPostgresCantStore checks that text Postgres refuses is a tool error asking for the text
// to be fixed, not for a later retry that would fail the same way.
func TestFlowAsksToFixTextPostgresCantStore(t *testing.T) {
	doc, err := os.ReadFile("../../internal/interview/example.json")
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	text, isError := submit(t, connect(t, saveBadText), doc)
	if !isError {
		t.Fatalf("refused text answered as success: %s", text)
	}
	if !strings.Contains(text, "Fix the text") {
		t.Errorf("error %q does not ask for the text to be fixed", text)
	}
	if strings.Contains(text, "again later") {
		t.Errorf("error %q tells the agent to retry unchanged", text)
	}
}

// TestFlowMCPNeedsSignIn checks that with sign-in on, /mcp without a token is refused with the pointer
// Claude follows to sign in, and that the discovery document is public.
func TestFlowMCPNeedsSignIn(t *testing.T) {
	service := httptest.NewServer(handler(config.Config{PublicURL: "https://agneta.example.com", IdentityFake: true, AllowedEmailDomain: "example.com"}, quiet, nil, saveNothing))
	t.Cleanup(service.Close)

	resp, err := http.Post(service.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST /mcp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST /mcp status = %d, want 401", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Errorf("WWW-Authenticate = %q, want a resource_metadata pointer", resp.Header.Get("WWW-Authenticate"))
	}

	for path, want := range map[string]int{
		"/.well-known/oauth-protected-resource/mcp": http.StatusOK,
		"/.well-known/oauth-authorization-server":   http.StatusOK,
		"/health":  http.StatusOK,
		"/unknown": http.StatusNotFound,
	} {
		resp, err := http.Get(service.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s status = %d, want %d", path, resp.StatusCode, want)
		}
	}
}

// TestFlowSavesTheSubmittedReport checks that save receives the report as submitted, not an empty or partial one.
func TestFlowSavesTheSubmittedReport(t *testing.T) {
	doc, err := os.ReadFile("../../internal/interview/example.json")
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	saved := make(chan interview.Report, 1)
	save := func(_ context.Context, r interview.Report) (int64, error) {
		saved <- r
		return 1, nil
	}
	if text, isError := submit(t, connect(t, save), doc); isError {
		t.Fatalf("submit failed: %s", text)
	}

	var want interview.Report
	if err := json.Unmarshal(doc, &want); err != nil {
		t.Fatalf("decode example: %v", err)
	}
	if got := <-saved; !reflect.DeepEqual(got, want) {
		t.Errorf("save got %+v, want %+v", got, want)
	}
}
