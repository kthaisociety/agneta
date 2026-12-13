// Package mcpserver serves agneta's MCP tools over streamable HTTP (docs/adr/0001).
package mcpserver

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kthaisociety/agneta/internal/db"
	"github.com/kthaisociety/agneta/internal/interview"
	"github.com/kthaisociety/agneta/internal/signin"
)

// Authors finds the person behind a grant ID; signin.Service.Author is one. It is nil when sign-in is off.
// ok false with a nil error means the grant has ended. An error means the lookup failed, such as Postgres being
// down: submit_report then answers with a tool error saying to try again later, stores nothing, and never says
// the sign-in has ended.
type Authors func(ctx context.Context, grantID string) (author signin.Grant, ok bool, err error)

// SubmitReport is the tool the interview skill calls with an approved report.
const SubmitReport = "submit_report"

const submitDescription = "Submit one interview report to agneta, only after the Advisor has approved every " +
	"question and answer. The arguments are the report itself. If the result lists problems, fix only what it " +
	"names, never invent content, and call it again. A stored report comes back with stored: true."

// CheckAccess is the tool the interview skill calls first, so a broken sign-in shows up before any question.
const CheckAccess = "check_access"

const checkDescription = "Check that this Agneta connection is signed in and working. Call it once, before " +
	"the interview starts. If the call fails, stop and ask the Advisor to reconnect the Agneta connector " +
	"in Claude's settings, then try again."

// checkAccessSchema is check_access's input schema: no arguments. A .json file, like every schema (PCR 0004).
//
//go:embed check_access.json
var checkAccessSchema []byte

// authorized is check_access's whole answer. Reaching the tool at all means the token check let the call in.
const authorized = `{"authorized":true}`

// receipt is the result of a valid submission.
type receipt struct {
	Accepted    bool `json:"accepted"`
	Stored      bool `json:"stored"`
	RecordCount int  `json:"record_count"`
}

// SaveFunc stores a valid report and returns its id; db.SaveReport is one.
type SaveFunc func(ctx context.Context, report interview.Report) (int64, error)

// Handler returns the stateless MCP endpoint with the submit_report and check_access tools. authors finds who
// is submitting; pass nil when sign-in is off. save stores each valid report.
func Handler(logger *slog.Logger, authors Authors, save SaveFunc) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "agneta", Version: "0.1.0"}, nil)
	// The low-level AddTool publishes schema.json unchanged and leaves validation to interview.Validate.
	server.AddTool(&mcp.Tool{
		Name:        SubmitReport,
		Description: submitDescription,
		InputSchema: json.RawMessage(interview.Schema()),
	}, submitReport(logger, authors, save))
	// Reaching this handler means the request passed the token check in front of /mcp, if sign-in is on.
	server.AddTool(&mcp.Tool{
		Name:        CheckAccess,
		Description: checkDescription,
		InputSchema: json.RawMessage(checkAccessSchema),
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: authorized}}}, nil
	})
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
}

// submitReport validates the arguments and stores a valid report with save; problems come back as tool errors.
// With sign-in on, it also finds the author through the grant, and refuses if the grant has ended.
func submitReport(logger *slog.Logger, authors Authors, save SaveFunc) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// With sign-in on, the token check put the caller's grant ID in TokenInfo. Each pointer on the way can
		// be nil (sign-in off, or no token), and && stops at the first nil, so nothing is read through one.
		if authors != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
			author, ok, err := authors(ctx, req.Extra.TokenInfo.UserID)
			if err != nil {
				logger.Error("cannot find the report's author", "err", err)
				return failed("agneta could not check your sign-in just now. Nothing was saved; call submit_report " +
					"again later with the same report."), nil
			}
			if !ok {
				return failed("Your sign-in has ended. Ask the Advisor to reconnect the Agneta connector in " +
					"Claude's settings, then call submit_report again with the same report."), nil
			}
			// The author is stored with the report once the reports table has a column for it. Never return or log it.
			_ = author
		}

		doc := []byte(req.Params.Arguments)
		if err := interview.Validate(doc); err != nil {
			return failed("The report is invalid. Fix every problem below and call submit_report again.\n" + err.Error()), nil
		}
		var report interview.Report
		if err := json.Unmarshal(doc, &report); err != nil {
			return nil, err
		}
		id, err := save(ctx, report)
		if errors.Is(err, db.ErrBadText) {
			logger.Error("cannot store report", "err", err)
			return failed("agneta can't store this report as written: a name, question or answer has characters it " +
				"can't store, such as a NUL byte or a special space. Fix the text and call submit_report again."), nil
		}
		if err != nil {
			logger.Error("cannot store report", "err", err)
			return failed("agneta could not store the report. Nothing was saved; call submit_report again later."), nil
		}
		logger.Info("report stored", "id", id, "records", len(report.Segments))
		body, err := json.Marshal(receipt{Accepted: true, Stored: true, RecordCount: len(report.Segments)})
		if err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
	}
}

// failed returns a tool result the agent sees as a failed call.
func failed(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
