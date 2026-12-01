package workflow

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// Real run 16: autopilot answered DEC-1 before the plan, ResolveDecision
// marked the requirement that cites it stale, and the finished, merged run
// showed "1 item may be invalid since DEC-1 changed" on every page with an
// empty inbox. Autopilot now acknowledges stale marks its own answer left on
// requirements alone; a mark on built work stays for a person.
func TestAutopilotAcksRequirementOnlyStale(t *testing.T) {
	for _, tc := range []struct {
		name      string
		withTask  bool
		wantStale int
	}{
		{"answered before any task: acknowledged by autopilot", false, 0},
		{"answered after a task was built on it: left for a person", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fp := model.NewFakeProvider()
			eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled, Autopilot: config.AutopilotConfig{Enabled: true}})
			ctx := context.Background()
			ini := &domain.Initiative{Title: "x", Description: "todo pending"}
			if err := db.CreateInitiative(ctx, ini); err != nil {
				t.Fatal(err)
			}
			req := &domain.Requirement{InitiativeID: ini.ID, Code: "REQ-1", Statement: "todo --pending", Priority: domain.PriorityMust, Status: domain.RequirementApproved}
			if err := db.CreateRequirement(ctx, req); err != nil {
				t.Fatal(err)
			}
			dec := &domain.Decision{InitiativeID: ini.ID, Code: "DEC-1", Type: domain.DecisionType("design"),
				Question: "What should --pending do with no arguments?", Options: []string{"No-op", "Error"}, Recommendation: "No-op", Status: domain.DecisionOpen}
			if err := db.CreateDecision(ctx, dec); err != nil {
				t.Fatal(err)
			}
			if err := db.WireRequirementDerivedFromDecision(ctx, ini.ID, req.ID, dec.ID); err != nil {
				t.Fatal(err)
			}
			if tc.withTask {
				if err := db.CreateTask(ctx, &domain.Task{InitiativeID: ini.ID, Title: "t", Statement: "s", Priority: domain.PriorityMust}, req.ID, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.SetInitiativeStatus(ctx, ini.ID, domain.InitiativeApproved, store.ActorOrchestrator); err != nil {
				t.Fatal(err)
			}
			eng.apResolveDecisions(ctx, ini.ID)
			got, err := db.GetDecision(ctx, dec.ID)
			if err != nil || got.Status != domain.DecisionDecided {
				t.Fatalf("decision = %+v, %v; want decided by autopilot", got, err)
			}
			items, err := db.ListStaleItems(ctx, ini.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != tc.wantStale {
				t.Fatalf("active stale marks = %+v, want %d", items, tc.wantStale)
			}
			if !tc.withTask {
				all, _ := db.ListAllStaleMarks(ctx, ini.ID)
				if len(all) != 1 || all[0].ClearedBy != store.ActorAutopilot {
					t.Fatalf("the requirement mark should stay in the timeline, cleared by autopilot: %+v", all)
				}
			}
		})
	}
}
