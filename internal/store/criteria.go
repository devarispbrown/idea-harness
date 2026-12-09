package store

import "github.com/devarispbrown/idea-harness/internal/domain"

// storedCriteria is what is written for a requirement's criteria: the criteria
// without Evidence, which is a read-time enrichment of API responses and must
// never reach the table (it would change the stored JSON, and with it every
// "did the criteria change" comparison).
func storedCriteria(in []domain.AcceptanceCriterion) []domain.AcceptanceCriterion {
	dirty := false
	for _, c := range in {
		if c.Evidence != nil {
			dirty = true
			break
		}
	}
	if !dirty {
		return in
	}
	out := append([]domain.AcceptanceCriterion(nil), in...)
	for i := range out {
		out[i].Evidence = nil
		out[i].AwaitingPerson = false
	}
	return out
}
