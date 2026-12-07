package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kthaisociety/agneta/internal/interview"
)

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
		return 0, fmt.Errorf("insert report: %w", err)
	}

	for position, segment := range report.Segments {
		_, err := tx.Exec(ctx,
			`INSERT INTO records (report_id, position, question, answer) VALUES ($1, $2, $3, $4)`,
			reportID, position, segment.Question, segment.Answer,
		)
		if err != nil {
			return 0, fmt.Errorf("insert record %d: %w", position, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return reportID, nil
}
