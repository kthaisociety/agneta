package db

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kthaisociety/agneta/internal/db/dbtest"
	"github.com/kthaisociety/agneta/internal/interview"
)

// testPool opens a new, migrated database for the test, or skips the test when TEST_DATABASE_URL isn't set.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := Open(context.Background(), dbtest.EmptyDatabase(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := Migrate(context.Background(), pool, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return pool
}

// TestSaveReportStoresTheReportAndItsRecords checks that the example report is stored with one record per
// segment, in order.
func TestSaveReportStoresTheReportAndItsRecords(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	doc, err := os.ReadFile("../interview/example.json")
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	var report interview.Report
	if err := json.Unmarshal(doc, &report); err != nil {
		t.Fatalf("decode example: %v", err)
	}

	id, err := SaveReport(ctx, pool, report)
	if err != nil {
		t.Fatalf("SaveReport: %v", err)
	}

	var name, role, date string
	err = pool.QueryRow(ctx, `SELECT name, role, date::text FROM reports WHERE id = $1`, id).Scan(&name, &role, &date)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if name != report.Name || role != report.Role || date != report.Date {
		t.Errorf("stored report = %q, %q, %q; want: %q, %q, %q", name, role, date, report.Name, report.Role, report.Date)
	}

	rows, err := pool.Query(ctx, `SELECT question, answer FROM records WHERE report_id = $1 ORDER BY position`, id)
	if err != nil {
		t.Fatalf("read records: %v", err)
	}
	defer rows.Close()
	var stored []interview.Segment
	for rows.Next() {
		var segment interview.Segment
		if err := rows.Scan(&segment.Question, &segment.Answer); err != nil {
			t.Fatalf("scan record: %v", err)
		}
		stored = append(stored, segment)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read records: %v", err)
	}

	if len(stored) != len(report.Segments) {
		t.Fatalf("stored %d records, want %d", len(stored), len(report.Segments))
	}
	for i := range stored {
		if stored[i] != report.Segments[i] {
			t.Errorf("record %d = %+v, want %+v", i, stored[i], report.Segments[i])
		}
	}
}

// TestSaveReportMarksTextPostgresCantStore checks that text the schema allows but Postgres refuses is marked
// ErrBadText, so the agent is told to fix the text instead of retrying.
func TestSaveReportMarksTextPostgresCantStore(t *testing.T) {
	pool := testPool(t)
	cases := map[string]func(r *interview.Report){
		"em space name":            func(r *interview.Report) { r.Name = "\u2003" },
		"vertical tab name":        func(r *interview.Report) { r.Name = "\v" },
		"ideographic space answer": func(r *interview.Report) { r.Segments[0].Answer = "\u3000" },
		"NUL in name":              func(r *interview.Report) { r.Name = "Ada\x00" },
		"NUL in question":          func(r *interview.Report) { r.Segments[0].Question = "q\x00" },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			report := interview.Report{
				Name:     "Ada Example",
				Role:     "Board member",
				Date:     "2026-01-01",
				Segments: []interview.Segment{{Question: "q", Answer: "a"}},
			}
			breakIt(&report)
			_, err := SaveReport(context.Background(), pool, report)
			if !errors.Is(err, ErrBadText) {
				t.Errorf("err = %v, want ErrBadText", err)
			}
		})
	}
}
