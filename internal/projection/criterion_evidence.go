package projection

import (
	"encoding/json"

	"context"
	"github.com/devarispbrown/idea-harness/internal/blob"
	"regexp"
	"strconv"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// criterionNoteRe splits the Note of a machine-verified criterion:
// "<command> → exit <n>: <redacted tail>" (workflow.verifyEvidenceNote).
var criterionNoteRe = regexp.MustCompile(`(?s)^(.*?) → exit (-?\d+):[ ]?(.*)$`)

// structuredVerifyResults reads the `verify_result.recorded` record of every
// change set of the requirements' initiative, oldest first, so a later round's
// result replaces an earlier one. A command that never started is not a result.
func structuredVerifyResults(ctx context.Context, db *store.DB, blobs *blob.Store, reqs []domain.Requirement) (map[string]*domain.CriterionEvidence, error) {
	out := map[string]*domain.CriterionEvidence{}
	if blobs == nil || len(reqs) == 0 {
		return out, nil
	}
	sets, err := db.ListChangeSets(ctx, reqs[0].InitiativeID)
	if err != nil {
		return nil, err
	}
	for _, cs := range sets {
		ev, found, err := db.LatestEvent(ctx, "verify_result", cs.ID, "verify_result.recorded")
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		b, err := blobs.Get(ev.PayloadDigest)
		if err != nil {
			continue // a record that cannot be read is no result; the Note may still say
		}
		var rec struct {
			Results []struct {
				Key      string `json:"key"`
				Command  string `json:"command"`
				Ran      bool   `json:"ran"`
				ExitCode int    `json:"exit_code"`
				Passed   bool   `json:"passed"`
				Tail     string `json:"tail"`
			} `json:"results"`
		}
		if json.Unmarshal(b, &rec) != nil {
			continue
		}
		for _, r := range rec.Results {
			if r.Ran {
				out[r.Key] = &domain.CriterionEvidence{Command: r.Command, ExitCode: r.ExitCode, Passed: r.Passed, Tail: r.Tail}
			}
		}
	}
	return out, nil
}

// AttachCriterionEvidence fills each criterion's Evidence with its most recent
// machine verify result, read from the evidence the apply recorded. It is
// response-only: nothing it sets is stored. A criterion that was never run by
// the machine (manual, or not applied yet) keeps a nil Evidence.
func AttachCriterionEvidence(ctx context.Context, db *store.DB, blobs *blob.Store, reqs []domain.Requirement) error {
	structured, err := structuredVerifyResults(ctx, db, blobs, reqs)
	if err != nil {
		return err
	}
	for i := range reqs {
		if len(reqs[i].AcceptanceCriteria) == 0 {
			continue
		}
		evs, err := db.ListEvidenceByRequirement(ctx, reqs[i].ID)
		if err != nil {
			return err
		}
		latest := map[string]*domain.CriterionEvidence{}
		newest := map[string]domain.VerificationStatus{}
		for _, ev := range evs {
			newest[ev.CriterionKey] = ev.Status
		}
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
			key := domain.CriterionKey(reqs[i].ID, j)
			// The structured result the check phase recorded wins; the evidence
			// Note is parsed only for data from before it existed.
			if ev := structured[key]; ev != nil {
				acs[j].Evidence = ev
			} else {
				acs[j].Evidence = latest[key]
			}
			acs[j].AwaitingPerson = newest[key] == domain.VerificationNeedsManual
		}
		reqs[i].AcceptanceCriteria = acs
	}
	return nil
}
