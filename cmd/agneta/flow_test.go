package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kthaisociety/agneta/internal/interview"
	"github.com/kthaisociety/agneta/internal/mcpserver"
)

// connect serves the service's handler and opens an MCP session to it, as a connector would.
func connect(t *testing.T, save mcpserver.SaveFunc) *mcp.ClientSession {
	t.Helper()
	service := httptest.NewServer(handler(slog.New(slog.NewTextHandler(io.Discard, nil)), save))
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
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "submit_report" {
		t.Fatalf("tools = %v, want only submit_report", tools.Tools)
	}
	if got, want := canonical(t, tools.Tools[0].InputSchema), canonical(t, json.RawMessage(interview.Schema())); !bytes.Equal(got, want) {
		t.Errorf("input schema differs from schema.json:\n got %s\nwant %s", got, want)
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

// saveFails stands in for a Postgres that is down. Stores nothing and returns an error
func saveFails(context.Context, interview.Report) (int64, error) {
	return 0, errors.New("connection refused to db.internal:5432")
}