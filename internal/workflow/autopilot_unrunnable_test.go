package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

// Run 5 of the real-model smoke: the PRD wrote a verify command with bash
// process substitution, the sandbox's sh rejected it every round, and the task
// parked only after both rounds, with a reason made of hashes. A command sh
// cannot run is not the implementer's to fix: park on the first round and say
// which criterion and why.
func TestAutopilotParksAtOnceOnAVerifyCommandShCannotRun(t *testing.T) {
	for _, tc := range []struct{ name, cmd, want string }{
		{"bash-only syntax", "grep -q x <(cat a_test.go)", "process substitution"},
		{"a syntax error sh reports", "check-syntax", "is not valid sh"},
		{"a bash builtin sh does not have", "[[ -f go.mod ]]", "[[ ]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAPFixCriteria(t, config.AutopilotConfig{MaxRoundsPerTask: 3}, []string{"Implement core"}, nil,
				[]domain.AcceptanceCriterion{{Metric: "m", Target: "t", Condition: "c", Verify: tc.cmd, VerifyKind: domain.VerifyCommand}})
			res := f.drive()
			if res.Outcome != DriveParked || res.Reason != domain.JudgmentFixRoundsExhausted {
				t.Fatalf("outcome %s, reason %q (%s)", res.Outcome, res.Reason, res.Why)
			}
			if got := f.attempts["Implement core"]; got != 1 {
				t.Fatalf("the agent ran %d times; a verify command sh cannot run must park on the first round", got)
			}
			rep := f.report()
			if len(rep.Parked) != 1 {
				t.Fatalf("parked = %+v", rep.Parked)
			}
			// The report shows the run, not "(not run)": evidence is recorded only
			// on apply, and this change set never was.
			cr := rep.Requirements[0].Criteria[0]
			if cr.Status != "unverified" || cr.LastRun == nil || cr.LastRun.Passed || cr.LastRun.ExitCode == 0 ||
				!strings.Contains(cr.LastRun.Line, "sh: 1:") || cr.LastRun.ChangeSet == "" {
				t.Fatalf("criterion in the report = %+v, last run %+v", cr, cr.LastRun)
			}
			// After a PRD revision rewrites the command, the old run is not
			// shown next to the new command.
			reqs, _ := f.db.ListRequirements(context.Background(), f.iniID)
			reqs[0].AcceptanceCriteria[0].Verify = "test -f go.mod"
			if err := f.db.UpdateRequirement(context.Background(), &reqs[0]); err != nil {
				t.Fatal(err)
			}
			if lr := f.report().Requirements[0].Criteria[0].LastRun; lr != nil {
				t.Fatalf("a rewritten command shows the old command's run: %+v", lr)
			}
			why := rep.Parked[0].Why
			for _, w := range []string{"AC-1", tc.want, "The implementer cannot fix a verify command", "idea reject PRD"} {
				if !strings.Contains(why, w) {
					t.Fatalf("why lacks %q: %s", w, why)
				}
			}
		})
	}
}

// A criterion that fails the same way twice parks with a reason a person can
// read: which criterion, and the line of output that says why, not
// criterion:<id>:<n> and finding hashes.
func TestAutopilotParkReasonNamesTheFailedCriterion(t *testing.T) {
	f := newAPFixCriteria(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil,
		[]domain.AcceptanceCriterion{{Metric: "m", Target: "t", Condition: "c", Verify: "check-crit", VerifyKind: domain.VerifyCommand}})
	f.critFail = func(string) bool { return true }
	res := f.drive()
	if res.Outcome != DriveParked {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	if got := f.attempts["Implement core"]; got != 2 {
		t.Fatalf("the agent ran %d times, want 2 (no progress)", got)
	}
	why := f.report().Parked[0].Why
	if !strings.Contains(why, "AC-1 failed: criterion failed") || strings.Contains(why, "criterion:") || strings.Contains(why, "@#") {
		t.Fatalf("why is not readable: %s", why)
	}
}

// The same words from a test that ran the implementer's own broken script are
// an ordinary failure: the verify command ran. That goes back as a fix round.
func TestAutopilotNestedShErrorIsAFixRound(t *testing.T) {
	f := newAPFixCriteria(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil,
		[]domain.AcceptanceCriterion{{Metric: "m", Target: "t", Condition: "c", Verify: "check-nested", VerifyKind: domain.VerifyCommand}})
	f.drive()
	if got := f.attempts["Implement core"]; got != 2 {
		t.Fatalf("the agent ran %d times; a nested sh error must get a fix round (then no progress parks at 2)", got)
	}
	if why := f.report().Parked[0].Why; strings.Contains(why, "cannot fix a verify command") {
		t.Fatalf("parked as an unrunnable command: %s", why)
	}
}

func TestFailureLineStripsControl(t *testing.T) {
	if got := failureLine("\x1b]0;x\x07\x1b[31mError: boom\x1b[0m\r"); got != "Error: boom" {
		t.Fatalf("failureLine = %q", got)
	}
}
