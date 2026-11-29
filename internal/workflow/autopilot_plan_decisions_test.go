package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// Run 10: architecture raised DEC-2, the plan cited it, and the plan reviewer
// (which saw only project_memory, the decided decisions) reported DEC-2 as
// missing; autopilot recorded the decision only after the plan review. Under
// autopilot a design-stage decision is now settled before the plan is written,
// and the plan reviewer always reads the decisions the plan was written from.
func TestDesignDecisionSettledBeforePlan(t *testing.T) {
	const q = "Which rate-limiting algorithm should be used?"
	for _, tc := range []struct {
		name     string
		ap       config.AutopilotConfig
		driving  bool
		want     domain.DecisionStatus
		inReview string // text the plan reviewer's prompt must hold
	}{
		{"autopilot settles it before the plan", config.AutopilotConfig{Enabled: true}, true, domain.DecisionDecided, "(DECIDED: Token bucket)"},
		{"plan_gate keeps it a person's", config.AutopilotConfig{Enabled: true, PlanGate: true}, true, domain.DecisionOpen, "(recommendation: Token bucket)"},
		{"a manual advance never decides", config.AutopilotConfig{Enabled: true}, false, domain.DecisionOpen, "(recommendation: Token bucket)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fp := model.NewFakeProvider()
			eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}, Autopilot: tc.ap})
			ctx := context.Background()
			ini := &domain.Initiative{Title: "x", Description: "rate limit the API"}
			if err := db.CreateInitiative(ctx, ini); err != nil {
				t.Fatal(err)
			}
			req := &domain.Requirement{InitiativeID: ini.ID, Code: "REQ-1", Statement: "Per-key rate limit", Priority: domain.PriorityMust, Status: domain.RequirementApproved}
			if err := db.CreateRequirement(ctx, req); err != nil {
				t.Fatal(err)
			}
			if err := db.SetInitiativeStatus(ctx, ini.ID, domain.InitiativeApproved, store.ActorOrchestrator); err != nil {
				t.Fatal(err)
			}
			fp.SetResponse("architecture", `{"summary":"s","components":[{"name":"c","responsibility":"r"}],
				"decisions":[{"question":"`+q+`","options":["Token bucket","Fixed window"],"recommendation":"Token bucket","requirements":["REQ-1"]}]}`)
			run := ctx
			if tc.driving {
				// As apAdvance does: the step claims the initiative (running), so
				// apResolveDecisions alone no longer sees the plan phase and
				// plan_gate must be checked by apSettleBeforePlan (review).
				if err := db.ClaimInitiativeRunning(ctx, ini.ID, domain.InitiativeApproved); err != nil {
					t.Fatal(err)
				}
				run = apDrivingContext(ctx)
			}
			if _, err := eng.Advance(run, ini.ID); err != nil {
				t.Fatal(err)
			}
			decs, _ := db.ListDecisions(ctx, ini.ID)
			if len(decs) != 1 || decs[0].Status != tc.want {
				t.Fatalf("decisions = %+v, want one %s", decs, tc.want)
			}
			var plan, review string
			for _, c := range fp.Calls() {
				switch c.JSONSchemaName {
				case "execution_plan":
					plan = c.System
				case "plan_review":
					review = c.System
				}
			}
			if plan == "" || review == "" {
				t.Fatal("the plan or its review never ran")
			}
			if !strings.Contains(review, "Per-key rate limit") {
				t.Error("plan review prompt lacks the requirements it traces tasks to")
			}
			for name, prompt := range map[string]string{"plan": plan, "plan review": review} {
				if !strings.Contains(prompt, q+" "+tc.inReview) {
					t.Errorf("%s prompt lacks %q", name, q+" "+tc.inReview)
				}
			}
		})
	}
}
