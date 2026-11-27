package store

import (
	"context"
	"database/sql"
)

// DeleteEvidenceByDigest removes a requirement's machine-written evidence that
// was recorded from one verify-results record (its EvidenceDigest). Reverting a
// change set uses it: the pass came from running that change set's code, so it
// goes with the code, whatever status the requirement has reached.
func (db *DB) DeleteEvidenceByDigest(ctx context.Context, requirementID, digest, verifiedBy, actor string) error {
	if digest == "" {
		return nil
	}
	if actor == "" {
		actor = ActorOrchestrator
	}
	return db.Apply(ctx, Event{
		AggregateType: "requirement",
		AggregateID:   requirementID,
		Actor:         actor,
		EventType:     "requirement.evidence_withdrawn",
		Operation:     "machine evidence removed on revert",
	}, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM verification_evidence WHERE requirement_id = ? AND verified_by = ? AND evidence_digest = ?`,
			requirementID, verifiedBy, digest)
		return err
	})
}
