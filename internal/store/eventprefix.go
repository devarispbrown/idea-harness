package store

import (
	"context"
	"database/sql"
	"errors"
)

// HasEventPrefix reports whether an aggregate has any event whose type starts
// with prefix ("autopilot."), without reading the log.
func (db *DB) HasEventPrefix(ctx context.Context, aggregateID, prefix string) (bool, error) {
	var one int
	err := db.sql.QueryRowContext(ctx,
		`SELECT 1 FROM events WHERE aggregate_id = ? AND substr(event_type, 1, ?) = ? LIMIT 1`,
		aggregateID, len(prefix), prefix).Scan(&one)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
