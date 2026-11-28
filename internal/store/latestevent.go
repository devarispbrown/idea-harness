package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// LatestEvent returns the newest event of one type on one aggregate, and false
// when there is none.
//
// The harness uses an event whose PayloadDigest names a blob as a small,
// append-only record of something it must be able to read back later without a
// table of its own: the verify commands frozen at plan approval, and each change
// set's per-criterion verify results (internal/workflow/acverify.go). Newest
// wins, so a re-approval or a re-run supersedes the earlier one without
// rewriting it.
func (db *DB) LatestEvent(ctx context.Context, aggregateType, aggregateID, eventType string) (EventRow, bool, error) {
	var e EventRow
	err := db.sql.QueryRowContext(ctx, `
		SELECT seq, id, aggregate_type, aggregate_id, actor, correlation_id, causation_id, operation, event_type, payload_digest, created_at
		FROM events WHERE aggregate_type = ? AND aggregate_id = ? AND event_type = ?
		ORDER BY seq DESC LIMIT 1`, aggregateType, aggregateID, eventType).
		Scan(&e.Seq, &e.ID, &e.AggregateType, &e.AggregateID, &e.Actor,
			&e.CorrelationID, &e.CausationID, &e.Operation, &e.EventType, &e.PayloadDigest, &e.CreatedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return EventRow{}, false, nil
	}
	if err != nil {
		return EventRow{}, false, fmt.Errorf("store: latest event: %w", err)
	}
	return e, true, nil
}
