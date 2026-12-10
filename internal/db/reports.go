package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kthaisociety/agneta/internal/interview"
)

// ErrBadText means Postgres refused the report's own text, such as a NUL byte or a space that only Postgres
// counts as whitespace. Only changing the text can fix it.
var ErrBadText = errors.New("postgres can't store the report's text")

// SaveReport stores report and its records in one transaction and returns the report's id. An error caused by
// the report's text wraps ErrBadText.
func SaveReport(ctx context.Context, pool *pgxpool.Pool, report interview.Report) (int64, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) // undoes everything unless Commit below succeeded

	var reportID int64
	err = tx.QueryRow(ctx,
		`INSERT INTO reports (name, date, role) VALUES ($1, $2, $3) RETURNING id`,
		report.Name, report.Date, report.Role,
	).Scan(&reportID)
	if err != nil {
		return 0, wrapBadText(fmt.Errorf("insert report: %w", err))
	}

	for position, segment := range report.Segments {
		_, err := tx.Exec(ctx,
			`INSERT INTO records (report_id, position, question, answer) VALUES ($1, $2, $3, $4)`,
			reportID, position, segment.Question, segment.Answer,
		)
		if err != nil {
			return 0, wrapBadText(fmt.Errorf("insert record %d: %w", position, err))
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return reportID, nil
}

// wrapBadText wraps err in ErrBadText when Postgres rejected the data itself.
func wrapBadText(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
		return fmt.Errorf("%w: %w", ErrBadText, err)
	}
	return err
}
