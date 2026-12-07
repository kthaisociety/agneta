package db

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kthaisociety/agneta/internal/interview"
)

// testPool connects to TEST_DATABASE_URL or skips the test when it isn't set
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	pool, err := Open(context.Background(), url)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(pool.Close)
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
