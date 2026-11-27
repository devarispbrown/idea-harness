package projection

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// criterionNoteRe splits the Note of a machine-verified criterion:
// "<command> → exit <n>: <redacted tail>" (workflow.verifyEvidenceNote).
var criterionNoteRe = regexp.MustCompile(`(?s)^(.*?) → exit (-?\d+):[ ]?(.*)$`)

// AttachCriterionEvidence fills each criterion's Evidence with its most recent
// machine verify result, read from the evidence the apply recorded. It is
// response-only: nothing it sets is stored. A criterion that was never run by
// the machine (manual, or not applied yet) keeps a nil Evidence.
func AttachCriterionEvidence(ctx context.Context, db *store.DB, reqs []domain.Requirement) error {
	for i := range reqs {
		if len(reqs[i].AcceptanceCriteria) == 0 {
			continue
		}
		evs, err := db.ListEvidenceByRequirement(ctx, reqs[i].ID)
		if err != nil {
			return err
		}
		latest := map[string]*domain.CriterionEvidence{}
		for _, ev := range evs { // oldest first: the last machine result wins
			if ev.VerifiedBy != "autopilot" {
				continue
			}
			m := criterionNoteRe.FindStringSubmatch(ev.Note)
			if m == nil {
				continue
			}
			code, err := strconv.Atoi(m[2])
			if err != nil {
				continue
			}
			latest[ev.CriterionKey] = &domain.CriterionEvidence{
				Command: strings.TrimSpace(m[1]), ExitCode: code, Passed: ev.Status == domain.VerificationPass, Tail: m[3],
			}
		}
		// Copy the criteria so a slice shared with the caller is not written to.
		acs := append([]domain.AcceptanceCriterion(nil), reqs[i].AcceptanceCriteria...)
		for j := range acs {
			acs[j].Evidence = latest[domain.CriterionKey(reqs[i].ID, j)]
		}
		reqs[i].AcceptanceCriteria = acs
	}
	return nil
}
