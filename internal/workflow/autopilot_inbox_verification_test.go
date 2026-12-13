package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// A requirement failed after the initiative completed parks it on
// `verification`; the inbox then lists that requirement with the way on.
func TestAutopilotInboxListsAFailedRequirement(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	req := &domain.Requirement{InitiativeID: f.iniID, Code: "REQ-9", Statement: "Exports are signed", Status: domain.RequirementApproved, Priority: domain.PriorityMust}
	if err := f.db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := f.db.MarkRequirementFailed(ctx, req.ID, store.HumanActor); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetInitiativeStatus(ctx, f.iniID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	if err := f.db.NeedsHumanJudgment(ctx, f.iniID, domain.JudgmentVerification, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	items, err := f.eng.Inbox(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	var got *InboxItem
	for i := range items {
		if items[i].Kind == "verification" {
			got = &items[i]
		}
	}
	if got == nil {
		t.Fatalf("no verification item: %+v", items)
	}
	if !strings.Contains(got.Detail, "idea verify REQ-9 --pass|--waive") || len(got.Actions) != 2 ||
		got.Actions[0].Body["pass"] != true || got.Actions[1].Body["waived"] != true || !strings.HasSuffix(got.Actions[0].Path, "/verify") {
		t.Errorf("verification item = %+v", got)
	}
}

// A failure nobody retried for two weeks drops out of the inbox.
func TestFailedInboxItemAges(t *testing.T) {
	ini := domain.Initiative{ID: "i1", FailureReason: "boom", UpdatedAt: time.Now()}
	if _, ok := failedInboxItem(ini); !ok {
		t.Fatal("a fresh failure is not listed")
	}
	ini.UpdatedAt = time.Now().Add(-inboxFailedMaxAge - time.Hour)
	if _, ok := failedInboxItem(ini); ok {
		t.Fatal("a failure older than the limit is still listed")
	}
}
