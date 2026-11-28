package store

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestAcceptanceCriteriaLegacyRowDecodes: a requirement row written before
// criteria carried verify fields (acceptance_criteria_json without them) reads
// back with the fields empty, and re-saving it unchanged is not a revision --
// it must not rewrite the stored JSON or reopen the requirement's verification.
func TestAcceptanceCriteriaLegacyRowDecodes(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	req := &domain.Requirement{
		InitiativeID: ini.ID, Code: "REQ-1", Statement: "s", Priority: domain.PriorityMust,
		Status:             domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{{Metric: "m", Target: "1", Condition: "c"}},
	}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	const legacy = `[{"metric":"m","target":"1","condition":"c"}]`
	if _, err := db.SQL().ExecContext(ctx, `UPDATE requirements SET acceptance_criteria_json = ? WHERE id = ?`, legacy, req.ID); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetRequirementByRef(ctx, ini.ID, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.AcceptanceCriteria) != 1 || got.AcceptanceCriteria[0].Verify != "" || got.AcceptanceCriteria[0].VerifyKind != "" {
		t.Fatalf("legacy row decoded wrong: %+v", got.AcceptanceCriteria)
	}
	if err := db.UpdateRequirement(ctx, got); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.SQL().QueryRowContext(ctx, `SELECT acceptance_criteria_json FROM requirements WHERE id = ?`, req.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != legacy {
		t.Fatalf("re-saving a legacy requirement rewrote its criteria: %s", stored)
	}

	// A criterion that gains a verify command IS a changed criterion.
	got.AcceptanceCriteria[0].Verify = "test -f hello.txt"
	got.AcceptanceCriteria[0].VerifyKind = domain.VerifyCommand
	if err := db.UpdateRequirement(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, err := db.GetRequirementByRef(ctx, ini.ID, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.AcceptanceCriteria[0].Verify != "test -f hello.txt" || again.AcceptanceCriteria[0].VerifyKind != domain.VerifyCommand {
		t.Fatalf("verify did not persist: %+v", again.AcceptanceCriteria)
	}
}
