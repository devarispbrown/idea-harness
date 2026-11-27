package projection

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/blob"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// TestAttachCriterionEvidencePrefersTheStructuredResult: the check phase's
// `verify_result.recorded` record is the source; the Note is read only when
// there is no record (data from before it existed).
func TestAttachCriterionEvidencePrefersTheStructuredResult(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	blobs, err := blob.New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	req := &domain.Requirement{InitiativeID: ini.ID, Statement: "s", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{
			{Metric: "a", Target: "b", Condition: "c", Verify: "go test ./x", VerifyKind: domain.VerifyCommand},
			{Metric: "d", Target: "e", Condition: "f", Verify: "legacy-cmd", VerifyKind: domain.VerifyCommand},
		}}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{InitiativeID: ini.ID, Title: "t", Statement: "s", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, req.ID, nil); err != nil {
		t.Fatal(err)
	}
	cs := &domain.ChangeSet{InitiativeID: ini.ID, TaskID: task.ID, PatchDigest: "x"}
	if err := db.CreateChangeSet(ctx, cs); err != nil {
		t.Fatal(err)
	}
	k0, k1 := domain.CriterionKey(req.ID, 0), domain.CriterionKey(req.ID, 1)
	rec, _ := json.Marshal(map[string]any{"change_set_id": cs.ID, "results": []map[string]any{
		{"key": k0, "command": "go test ./x", "ran": true, "exit_code": 1, "passed": false, "tail": "--- FAIL: TestX"},
		{"key": k1, "command": "never-ran", "ran": false},
	}})
	digest, err := blobs.Put(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyNoop(ctx, store.Event{AggregateType: "verify_result", AggregateID: cs.ID,
		Actor: store.ActorOrchestrator, EventType: "verify_result.recorded", PayloadDigest: digest}); err != nil {
		t.Fatal(err)
	}
	// Legacy data for criterion 1, and a Note that disagrees for criterion 0.
	for _, ev := range []*domain.VerificationEvidence{
		{InitiativeID: ini.ID, RequirementID: req.ID, CriterionKey: k0, Kind: domain.VerificationAcceptance, Status: domain.VerificationPass,
			VerifiedBy: "autopilot", Note: "go test ./x → exit 0: stale note"},
		{InitiativeID: ini.ID, RequirementID: req.ID, CriterionKey: k1, Kind: domain.VerificationAcceptance, Status: domain.VerificationPass,
			VerifiedBy: "autopilot", Note: "legacy-cmd → exit 0: from a note"},
	} {
		if err := db.CreateVerificationEvidence(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	reqs, err := db.ListRequirements(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := AttachCriterionEvidence(ctx, db, blobs, reqs); err != nil {
		t.Fatal(err)
	}
	e0, e1 := reqs[0].AcceptanceCriteria[0].Evidence, reqs[0].AcceptanceCriteria[1].Evidence
	if e0 == nil || e0.ExitCode != 1 || e0.Passed || e0.Tail != "--- FAIL: TestX" {
		t.Fatalf("criterion 0 = %+v, want the structured result (exit 1), not the note", e0)
	}
	if e1 == nil || e1.Command != "legacy-cmd" || e1.Tail != "from a note" {
		t.Fatalf("criterion 1 = %+v, want the legacy Note's", e1)
	}
}
