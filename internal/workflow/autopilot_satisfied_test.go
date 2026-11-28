package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

var apMachineCrit = []domain.AcceptanceCriterion{
	{Metric: "reversal", Target: "correct", Condition: "for unicode", Verify: "check-crit rev", VerifyKind: domain.VerifyCommand},
}

// The third real-model run: TASK-1 built and verified the requirement, and a
// planner-made TASK-2 ("verify and harden") changed nothing.
func TestAutopilotSatisfiedNoOp(t *testing.T) {
	ctx := context.Background()

	t.Run("a NoOp with every criterion passing is satisfied; the dependent runs and the release merges", func(t *testing.T) {
		f := newAPFixCriteria(t, config.AutopilotConfig{}, []string{"Build", "Verify", "Extra"},
			map[string][]string{"Verify": {"Build"}, "Extra": {"Verify"}}, apMachineCrit)
		f.alias = map[string]string{"Verify": "Build"}
		res := f.drive()
		if res.Outcome != DriveComplete {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		if res.Release == nil || !res.Release.Merged {
			t.Fatalf("release = %+v", res.Release)
		}
		if got := f.attempts["Verify"]; got != 1 {
			t.Fatalf("the satisfied task ran %d times, want 1 (no fix round)", got)
		}
		if got := f.attempts["Extra"]; got != 1 {
			t.Fatalf("the dependent ran %d times, want 1", got)
		}
		task, _ := f.db.GetTask(ctx, f.tasks["Verify"].ID)
		if task.Status != domain.TaskDone {
			t.Fatalf("satisfied task status = %s", task.Status)
		}
		sets := f.csFor("Verify")
		if len(sets) != 1 || !sets[0].NoOp || sets[0].Status != domain.ChangeSetRejected {
			t.Fatalf("change sets = %+v", sets)
		}
		rep := f.report()
		if len(rep.Satisfied) != 1 || rep.Satisfied[0].Task != "TASK-2" || !strings.Contains(rep.Satisfied[0].Why, "REQ-1") {
			t.Fatalf("satisfied = %+v", rep.Satisfied)
		}
		if len(rep.Parked) != 0 {
			t.Fatalf("parked = %+v", rep.Parked)
		}
		journaled := false
		entries, _ := f.eng.apJournal(ctx, f.iniID)
		for _, en := range entries {
			journaled = journaled || en.Type == apEvSatisfied
		}
		if !journaled {
			t.Fatal("autopilot.satisfied was not journaled")
		}
		if n := humanTransitions(t, f.db); n != 0 {
			t.Fatalf("%d events by a human", n)
		}
	})

	t.Run("a NoOp with a failing criterion still goes back, then parks", func(t *testing.T) {
		f := newAPFixCriteria(t, config.AutopilotConfig{}, []string{"Build", "Verify"},
			map[string][]string{"Verify": {"Build"}}, apMachineCrit)
		f.alias = map[string]string{"Verify": "Build"}
		f.critFail = func(title string) bool { return title == "Verify" }
		res := f.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		if got := f.attempts["Verify"]; got < 2 {
			t.Fatalf("the NoOp went back %d times, want a second round", got)
		}
		if rep := f.report(); len(rep.Satisfied) != 0 || len(rep.Parked) != 1 || rep.Parked[0].Task != "TASK-2" {
			t.Fatalf("report satisfied %+v parked %+v", rep.Satisfied, rep.Parked)
		}
	})

	t.Run("a NoOp for a task with no machine criteria still goes back, then parks", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"Build", "Verify"}, map[string][]string{"Verify": {"Build"}})
		f.alias = map[string]string{"Verify": "Build"}
		res := f.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		if rep := f.report(); len(rep.Satisfied) != 0 || len(rep.Parked) != 1 {
			t.Fatalf("report satisfied %+v parked %+v", rep.Satisfied, rep.Parked)
		}
		if got := f.attempts["Verify"]; got < 2 {
			t.Fatalf("the NoOp went back %d times, want a second round", got)
		}
	})

	t.Run("autopilot off: a NoOp is not satisfied", func(t *testing.T) {
		f := newAPFixCriteria(t, config.AutopilotConfig{}, []string{"Build"}, nil, apMachineCrit)
		cs := &domain.ChangeSet{InitiativeID: f.iniID, TaskID: f.tasks["Build"].ID, NoOp: true, Status: domain.ChangeSetReviewRequired}
		a := apAssessment{Signals: []string{"finding:no_op"}}
		// The decision is only ever asked from the autopilot fix loop; with the
		// requirement unverified and no results it is not satisfied regardless.
		if ok, _, err := f.eng.apSatisfiedNoOp(ctx, cs, a); err != nil || ok {
			t.Fatalf("satisfied = %v, %v for a change set with no review and no results", ok, err)
		}
	})
}
