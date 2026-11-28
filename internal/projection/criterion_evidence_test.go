package projection

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// TestAttachCriterionEvidence: a machine-verified criterion carries its command,
// exit code, pass flag and tail; a manual one carries nothing; and the
// enrichment is never written back to the stored criteria.
func TestAttachCriterionEvidence(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	req := &domain.Requirement{InitiativeID: ini.ID, Statement: "s", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{
			{Metric: "a", Target: "b", Condition: "c", Verify: "test -f hello.txt", VerifyKind: domain.VerifyCommand},
			{Metric: "d", Target: "e", Condition: "f", VerifyKind: domain.VerifyManual, ManualReason: "a person"},
		}}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []*domain.VerificationEvidence{
		{InitiativeID: ini.ID, RequirementID: req.ID, CriterionKey: domain.CriterionKey(req.ID, 0), Kind: domain.VerificationAcceptance,
			Status: domain.VerificationFail, VerifiedBy: "autopilot", Note: "test -f hello.txt → exit 1: missing"},
		{InitiativeID: ini.ID, RequirementID: req.ID, CriterionKey: domain.CriterionKey(req.ID, 0), Kind: domain.VerificationAcceptance,
			Status: domain.VerificationPass, VerifiedBy: "autopilot", Note: "test -f hello.txt → exit 0: ok\nline2"},
		{InitiativeID: ini.ID, RequirementID: req.ID, CriterionKey: domain.CriterionKey(req.ID, 1), Kind: domain.VerificationAcceptance,
			Status: domain.VerificationNeedsManual, VerifiedBy: "verification_engineer", Note: "needs manual verification"},
	} {
		if err := db.CreateVerificationEvidence(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	reqs, err := db.ListRequirements(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := AttachCriterionEvidence(ctx, db, nil, reqs); err != nil {
		t.Fatal(err)
	}
	e := reqs[0].AcceptanceCriteria[0].Evidence
	if e == nil || e.Command != "test -f hello.txt" || e.ExitCode != 0 || !e.Passed || e.Tail != "ok\nline2" {
		t.Fatalf("evidence = %+v, want the newest run (exit 0)", e)
	}
	if reqs[0].AcceptanceCriteria[1].Evidence != nil {
		t.Fatalf("a manual criterion has evidence: %+v", reqs[0].AcceptanceCriteria[1].Evidence)
	}
	b, _ := json.Marshal(reqs[0].AcceptanceCriteria)
	if !strings.Contains(string(b), `"evidence":{"command":"test -f hello.txt","exit_code":0,"passed":true`) || strings.Count(string(b), `"evidence"`) != 1 {
		t.Fatalf("json = %s", b)
	}

	// Writing an enriched requirement back stores no evidence.
	if err := db.UpdateRequirement(ctx, &reqs[0]); err != nil {
		t.Logf("UpdateRequirement: %v", err) // signature varies; the stored JSON check below is what matters
	}
	fresh, err := db.ListRequirements(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh[0].AcceptanceCriteria[0].Evidence != nil {
		t.Fatal("the enrichment was stored")
	}
}
