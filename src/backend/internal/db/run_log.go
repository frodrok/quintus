package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// RunLogEntry is a run with the names needed to show it in a list.
type RunLogEntry struct {
	Run
	QueryName      *string
	ConnectionName string
}

// RunFilter selects runs for the log. Nil and zero fields do not filter.
type RunFilter struct {
	ID        *uuid.UUID
	UserSub   *string    // only this user's runs
	Email     string     // part of the email address
	From, To  *time.Time // From is inclusive, To is exclusive
	Protected bool       // only runs that may have shown protected data
	Before    *uuid.UUID // continue after this run, for paging
	Limit     int
}

// ListRuns returns matching runs, newest first.
func (db *DB) ListRuns(ctx context.Context, f RunFilter) ([]*RunLogEntry, error) {
	// Protected includes ad-hoc runs, which are never masked, and runs from
	// before disclosure was recorded. Both are unknown rather than safe.
	const q = `
		SELECT r.id, r.user_sub, r.user_email, r.user_groups, r.user_role, r.connection_id, r.query_id,
		       r.sql, r.parameters, r.export_format, r.masked_columns, r.revealed_columns, r.row_mask,
		       r.started_at, r.finished_at, r.duration_ms, r.row_count, r.bytes_returned, r.status,
		       r.error_message, r.client_ip, r.user_agent, q.name, c.name
		FROM runs r
		JOIN connections c ON c.id = r.connection_id
		LEFT JOIN queries q ON q.id = r.query_id
		WHERE ($1::uuid IS NULL OR r.id = $1)
		  AND ($2::text IS NULL OR r.user_sub = $2)
		  AND position(lower($3::text) IN lower(r.user_email)) > 0
		  AND ($4::timestamptz IS NULL OR r.started_at >= $4)
		  AND ($5::timestamptz IS NULL OR r.started_at < $5)
		  AND (NOT $6::bool OR (r.status = 'success' AND r.row_count > 0 AND (
		        r.query_id IS NULL OR r.revealed_columns IS NULL
		        OR r.revealed_columns <> '[]' OR r.row_mask = 'bypassed')))
		  AND ($7::uuid IS NULL OR (r.started_at, r.id) < (SELECT b.started_at, b.id FROM runs b WHERE b.id = $7))
		ORDER BY r.started_at DESC, r.id DESC
		LIMIT $8`

	rows, err := db.pool.QueryContext(ctx, q, f.ID, f.UserSub, f.Email, f.From, f.To, f.Protected, f.Before, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()

	var out []*RunLogEntry
	for rows.Next() {
		var e RunLogEntry
		if err := rows.Scan(append(e.Run.fields(), &e.QueryName, &e.ConnectionName)...); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}
