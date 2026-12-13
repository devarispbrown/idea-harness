package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// TestAutopilotInboxFailedAndBudget: a run that failed outright, and one that
// stopped at its spending cap, are items a person must act on. Before, the
// failed run left the inbox empty and the cap stop was missing.
func TestAutopilotInboxFailedAndBudget(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)

	if err := f.db.FailInitiative(ctx, f.iniID, "workflow: execute: attempt did not complete within 15m0s"); err != nil {
		t.Fatal(err)
	}
	items, err := f.eng.Inbox(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	var failed *InboxItem
	for i := range items {
		if items[i].Kind == "failed" {
			failed = &items[i]
		}
	}
	if failed == nil {
		t.Fatalf("a failed initiative has no inbox item: %+v", items)
	}
	if !strings.Contains(failed.Title, "did not complete within 15m0s") || failed.ID != f.iniID+":failed" ||
		len(failed.Actions) != 1 || failed.Actions[0].Path != "/initiatives/"+f.iniID+"/retry" || failed.Actions[0].Method != "POST" {
		t.Errorf("failed item = %+v", failed)
	}

	if err := f.db.SetInitiativeStatus(ctx, f.iniID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	if err := f.db.ParkForBudget(ctx, f.iniID, string(domain.InitiativePlanApproved), "$1.2000 of $1.0000"); err != nil {
		t.Fatal(err)
	}
	items, err = f.eng.Inbox(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	var budget *InboxItem
	for i := range items {
		if items[i].Kind == "budget" {
			budget = &items[i]
		}
	}
	if budget == nil {
		t.Fatalf("a spending-cap stop has no inbox item: %+v", items)
	}
	if !strings.Contains(budget.Detail, "idea budget "+f.iniID+" --set <usd>") || budget.Reason != string(domain.JudgmentBudget) {
		t.Errorf("budget item = %+v", budget)
	}
}
