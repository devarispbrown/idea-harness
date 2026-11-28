package workflow

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// A decision a person reopens mid-run stays open for the rest of the run and
// on the next one: ReopenDecision keeps the recommendation, so autopilot would
// otherwise answer it again on the very next step. Who reopened it is the actor
// of the decision.reopened event.
func TestAutopilotLeavesADecisionAPersonReopened(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A", "B"}, map[string][]string{"B": {"A"}})
	var d *domain.Decision
	f.agent = func(title string, n int, _ string) {
		switch {
		case title == "A" && n == 1:
			d = addDecision(t, f, "Which format?", []string{"csv", "tsv"}, "csv")
		case title == "B" && n == 1:
			// Autopilot answered it after A; a person takes it back while B runs.
			if got := decisionByID(t, f, d.ID); got.ResolvedBy != store.ActorAutopilot {
				t.Errorf("before the reopen: %+v", got)
			}
			if err := f.db.ReopenDecision(ctx, d.ID, store.HumanActor); err != nil {
				t.Errorf("reopen: %v", err)
			}
		}
	}
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
	if got := decisionByID(t, f, d.ID); got.Status != domain.DecisionOpen || got.ResolvedBy != "" {
		t.Fatalf("the reopened decision was answered again: %+v", got)
	}
	// The next run: nothing in memory, the journal and the events are all there is.
	f.eng.apResolveDecisions(ctx, f.iniID)
	if got := decisionByID(t, f, d.ID); got.Status != domain.DecisionOpen {
		t.Fatalf("the next run answered it: %+v", got)
	}
	// A different decision raised after the reopen is still autopilot's.
	other := addDecision(t, f, "Which locale?", []string{"en", "de"}, "de")
	f.eng.apResolveDecisions(ctx, f.iniID)
	if got := decisionByID(t, f, other.ID); got.ResolvedBy != store.ActorAutopilot {
		t.Fatalf("an unrelated decision was left: %+v", got)
	}
}

// A plan parked on its dependencies is still the plan awaiting a person.
func TestAutopilotPlanGateHoldsPlanDependencies(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{PlanGate: true}, []string{"A"}, nil)
	if err := f.db.NeedsHumanJudgment(ctx, f.iniID, domain.JudgmentPlanDependencies, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	d := addDecision(t, f, "Which?", []string{"One", "Two"}, "Two")
	f.eng.apResolveDecisions(ctx, f.iniID)
	if got := decisionByID(t, f, d.ID).Status; got != domain.DecisionOpen {
		t.Fatalf("status = %s, want open", got)
	}
}

// With prd_gate the questions are a person's only until the PRD is approved;
// after that autopilot answers them, as it does decisions.
func TestAutopilotAnswersQuestionsOnceThePRDIsApproved(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{PRDGate: true}, []string{"unused"}, nil)
	id := demoRun(t, f, config.AutopilotConfig{})
	before := openQuestions(t, f, id)
	if before == 0 {
		t.Skip("the demo model raised no open questions")
	}
	f.eng.apAnswerQuestions(ctx, id)
	if got := openQuestions(t, f, id); got != before {
		t.Fatalf("questions went from %d to %d while the PRD awaits approval", before, got)
	}
	ini, err := f.db.GetInitiative(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if ini.Status == domain.InitiativeNeedsHumanJudgment {
		if err := f.db.TransitionInitiative(ctx, id, domain.InitiativeApproved, store.HumanActor, domain.InitiativeNeedsHumanJudgment); err != nil {
			t.Fatal(err)
		}
	}
	f.eng.apAnswerQuestions(ctx, id)
	if got := openQuestions(t, f, id); got != 0 {
		t.Fatalf("%d questions still open after the PRD was approved", got)
	}
}

// A gate fails closed: needs_human_judgment with no recorded reason is not a
// phase the gate may skip. With prd_gate on, autopilot answers neither the
// questions nor the decisions.
func TestAutopilotGateHoldsOnAnUnrecordedJudgmentReason(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{PRDGate: true}, []string{"unused"}, nil)
	id := demoRun(t, f, config.AutopilotConfig{})
	before := openQuestions(t, f, id)
	if before == 0 {
		t.Skip("the demo model raised no open questions")
	}
	if err := f.db.NeedsHumanJudgment(ctx, id, "", store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	d := &domain.Decision{InitiativeID: id, Type: domain.DecisionProduct, Question: "Which?",
		Options: []string{"One", "Two"}, Recommendation: "Two", Status: domain.DecisionOpen}
	if err := f.db.CreateDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	f.eng.apAnswerQuestions(ctx, id)
	f.eng.apResolveDecisions(ctx, id)
	if got := openQuestions(t, f, id); got != before {
		t.Fatalf("questions went from %d to %d", before, got)
	}
	if got := decisionByID(t, f, d.ID); got.Status != domain.DecisionOpen {
		t.Fatalf("decision = %+v, want open", got)
	}
}
