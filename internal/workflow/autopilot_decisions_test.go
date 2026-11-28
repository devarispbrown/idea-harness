package workflow

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

func addDecision(t *testing.T, f *apFix, q string, opts []string, rec string) *domain.Decision {
	t.Helper()
	d := &domain.Decision{InitiativeID: f.iniID, Type: domain.DecisionArchitecture, Question: q,
		Options: opts, Recommendation: rec, Status: domain.DecisionOpen}
	if err := f.db.CreateDecision(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func decisionByID(t *testing.T, f *apFix, id string) domain.Decision {
	t.Helper()
	d, err := f.db.GetDecision(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return *d
}

// A decision raised while the run is executing (not at its start) is resolved
// with its recommendation, as autopilot, and the report lists it; one whose
// recommendation matches no option stays open and the run still completes.
func TestAutopilotResolvesDecisionsRaisedMidRun(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A", "B"}, map[string][]string{"B": {"A"}})
	var matched, unmatched *domain.Decision
	f.agent = func(title string, n int, _ string) {
		if title == "A" && n == 1 {
			matched = addDecision(t, f, "What representation should Reverse use?", []string{"Slice of runes", "Byte slice"}, "Option A")
			unmatched = addDecision(t, f, "Which cache?", []string{"Redis", "Memcached"}, "something else entirely")
		}
	}
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
	if matched == nil {
		t.Fatal("the agent hook never ran")
	}
	got := decisionByID(t, f, matched.ID)
	if got.Status != domain.DecisionDecided || got.Resolution != "Slice of runes" || got.ResolvedBy != store.ActorAutopilot {
		t.Fatalf("matched decision = %+v, want decided as autopilot with the recommended option", got)
	}
	if left := decisionByID(t, f, unmatched.ID); left.Status != domain.DecisionOpen {
		t.Fatalf("an unmatched recommendation was resolved: %+v", left)
	}
	rep := f.eng.mustReport(t, f.iniID)
	if len(rep.Decided) != 1 || rep.Decided[0].Kind != "decision" || rep.Decided[0].Item != matched.Code || rep.Decided[0].Chosen != "Slice of runes" {
		t.Fatalf("report.Decided = %+v", rep.Decided)
	}
}

// The gate for the phase keeps decisions a person's: prd_gate while the PRD is
// not approved, plan_gate while the plan is not. After both, autopilot decides.
func TestAutopilotDecisionGates(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		ap     config.AutopilotConfig
		status domain.InitiativeStatus
		want   domain.DecisionStatus
	}{
		{"prd_gate holds a draft PRD", config.AutopilotConfig{PRDGate: true}, domain.InitiativeDraft, domain.DecisionOpen},
		{"no gate resolves a draft", config.AutopilotConfig{}, domain.InitiativeDraft, domain.DecisionDecided},
		{"plan_gate holds the planning phase", config.AutopilotConfig{PlanGate: true}, domain.InitiativeApproved, domain.DecisionOpen},
		{"prd_gate does not hold the planning phase", config.AutopilotConfig{PRDGate: true}, domain.InitiativeApproved, domain.DecisionDecided},
		{"prd_gate does not hold execution", config.AutopilotConfig{PRDGate: true, PlanGate: true}, domain.InitiativePlanApproved, domain.DecisionDecided},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAPFix(t, tc.ap, []string{"A"}, nil)
			if err := f.db.SetInitiativeStatus(ctx, f.iniID, tc.status, store.ActorOrchestrator); err != nil {
				t.Fatal(err)
			}
			d := addDecision(t, f, "Which?", []string{"One", "Two"}, "Two")
			f.eng.apResolveDecisions(ctx, f.iniID)
			if got := decisionByID(t, f, d.ID).Status; got != tc.want {
				t.Fatalf("status = %s, want %s", got, tc.want)
			}
		})
	}
}

// Nothing open means nothing recorded; a second pass over a resolved decision
// does not journal it again.
func TestAutopilotResolveDecisionsIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	f.eng.apResolveDecisions(ctx, f.iniID)
	addDecision(t, f, "Which?", []string{"One", "Two"}, "Option 2")
	f.eng.apResolveDecisions(ctx, f.iniID)
	f.eng.apResolveDecisions(ctx, f.iniID)
	if rep := f.eng.mustReport(t, f.iniID); len(rep.Decided) != 1 || rep.Decided[0].Chosen != "Two" {
		t.Fatalf("Decided = %+v, want one entry choosing Two", rep.Decided)
	}
}
