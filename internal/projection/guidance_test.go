package projection

import (
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestBuildGuidanceTerminalState covers the nudge on a finished initiative:
// `idea status` printed "● complete" and then "→ Resolve open questions", which
// reads as work still owed on an initiative that verified and ended. A terminal
// state never suggests a next step; anything left open on it is described as
// part of the record instead.
func TestBuildGuidanceTerminalState(t *testing.T) {
	open := func(decisions, questions int) Understanding {
		var u Understanding
		for i := 0; i < decisions; i++ {
			u.Decisions = append(u.Decisions, DecisionView{Status: domain.DecisionOpen})
		}
		for i := 0; i < questions; i++ {
			u.Questions = append(u.Questions, QuestionView{Status: domain.QuestionOpen})
		}
		return u
	}

	cases := []struct {
		name          string
		status        domain.InitiativeStatus
		understanding Understanding
		wantAction    string
		wantWhy       []string // substrings the reason must contain
		wantNotInWhy  []string
	}{
		{
			name:       "complete with nothing open",
			status:     domain.InitiativeComplete,
			wantAction: "Nothing to do — this initiative is complete",
			wantWhy:    []string{"the work is done"},
		},
		{
			name:          "complete with open questions reads as informational",
			status:        domain.InitiativeComplete,
			understanding: open(0, 2),
			wantAction:    "Nothing to do — this initiative is complete",
			wantWhy:       []string{"2 open question(s)", "on the record", "nothing is waiting on you"},
			wantNotInWhy:  []string{"before proceeding"},
		},
		{
			name:          "complete with open decisions and questions names both",
			status:        domain.InitiativeComplete,
			understanding: open(1, 1),
			wantAction:    "Nothing to do — this initiative is complete",
			wantWhy:       []string{"1 decision(s)", "1 open question(s)"},
		},
		{
			name:          "a running initiative still gets the nudge",
			status:        domain.InitiativeRunning,
			understanding: open(0, 1),
			wantAction:    "Resolve open questions",
		},
		{
			name:          "a running initiative with an open decision still gets the nudge",
			status:        domain.InitiativeRunning,
			understanding: open(1, 0),
			wantAction:    "Resolve open decisions",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nm := BuildGuidance(domain.Initiative{Status: c.status}, c.understanding, nil, false)
			if nm.Action != c.wantAction {
				t.Fatalf("action: got %q, want %q", nm.Action, c.wantAction)
			}
			if c.status == domain.InitiativeComplete && strings.HasPrefix(nm.Action, "Resolve") {
				t.Fatalf("a terminal state must not ask for more work: %q", nm.Action)
			}
			for _, want := range c.wantWhy {
				if !strings.Contains(nm.Why, want) {
					t.Fatalf("why %q should contain %q", nm.Why, want)
				}
			}
			for _, notWant := range c.wantNotInWhy {
				if strings.Contains(nm.Why, notWant) {
					t.Fatalf("why %q should not contain %q", nm.Why, notWant)
				}
			}
		})
	}
}

// A gate stop (autopilot.prd_gate / plan_gate) is a passed review waiting for a
// person, not a review that did not converge: the guidance says approve, and
// never names findings that do not exist.
func TestBuildGuidanceGateStops(t *testing.T) {
	for reason, action := range map[domain.JudgmentReason]string{
		domain.JudgmentPRDGate:  "Approve the PRD",
		domain.JudgmentPlanGate: "Approve the execution plan",
	} {
		g := BuildGuidance(domain.Initiative{Status: domain.InitiativeNeedsHumanJudgment, JudgmentReason: reason}, Understanding{}, nil, false)
		if g.Action != action || strings.Contains(g.Why, "converge") || strings.Contains(g.Why, "findings") {
			t.Errorf("%s: guidance = %+v; want %q with no review-failure wording", reason, g, action)
		}
	}
}

// An autopilot park is about a task or a cap, never the PRD: real run 22's
// parked TASK-1 read "the PRD is paused … `idea approve` accepts the PRD".
func TestBuildGuidanceAutopilotParks(t *testing.T) {
	for reason, action := range map[domain.JudgmentReason]string{
		domain.JudgmentFixRoundsExhausted: "Look at the parked task",
		domain.JudgmentCapHit:             "Raise the autopilot cap",
		domain.JudgmentHardStop:           "Fix what stopped autopilot",
	} {
		g := BuildGuidance(domain.Initiative{Status: domain.InitiativeNeedsHumanJudgment, JudgmentReason: reason}, Understanding{}, nil, false)
		if g.Action != action || strings.Contains(g.Why, "PRD") || !strings.Contains(g.Why, "idea inbox") {
			t.Errorf("%s: guidance = %+v; want %q, pointing at the inbox and not the PRD", reason, g, action)
		}
	}
}

// A park's status carries its reason ("needs_human_judgment:plan_gate"). The
// title used to fall back to "Phase completed: <raw>", which the UI then put
// behind its own "Phase completed" badge.
func TestHumanizePhaseTransitionReason(t *testing.T) {
	for op, want := range map[string]string{
		"running->needs_human_judgment:plan_gate": "Ready for your judgment (plan gate)",
		"running->needs_human_judgment":           "Ready for your judgment",
		"running->plan_approved":                  "Plan approved",
		"running->some_new_status":                "some_new_status",
	} {
		if got := humanizePhaseTransition(op); got != want {
			t.Errorf("humanizePhaseTransition(%q) = %q, want %q", op, got, want)
		}
	}
}
