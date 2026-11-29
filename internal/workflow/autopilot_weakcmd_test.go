package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

// Real-model run 7: the reviewer faulted a criterion's frozen verify command
// (a high verify_hollow) and the task went back for a fix the implementer could
// not make. A finding about the command is advisory: no fix round, no park, and
// it is listed in the report's hotspots.
func TestAutopilotWeakVerifyCommandDoesNotSendTheTaskBack(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
	f.fp.EnqueueResponse("change_set_review", blockingReview("verify_weak_command",
		"REQ-1 criterion 2's verify command never searches for the ASCII case"))
	res := f.drive()
	if res.Outcome != DriveComplete {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	if got := f.attempts["Implement core"]; got != 1 {
		t.Fatalf("the agent ran %d times; a weak command is not a fix-round signal", got)
	}
	hs := f.report().Hotspots
	if len(hs.WeakVerify) != 1 || !strings.Contains(hs.WeakVerify[0], "ASCII case") || !strings.Contains(hs.WeakVerify[0], "CHG-1") {
		t.Fatalf("weak_verify = %v", hs.WeakVerify)
	}
}

// A hollow test the implementer can fix still goes back, and a weak command
// beside it does not change that.
func TestAutopilotHollowTestStillGoesBackBesideAWeakCommand(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
	f.fp.EnqueueResponse("change_set_review", `{"findings":[`+
		`{"severity":"high","confidence":"high","category":"verify_weak_command","finding":"command checks nothing","evidence":"e","impact":"i","recommendation":"r","path":"hello.txt","in_diff":true},`+
		`{"severity":"high","confidence":"high","category":"verify_hollow","finding":"TestX asserts nothing","evidence":"e","impact":"i","recommendation":"r","path":"hello.txt","in_diff":true}]}`)
	res := f.drive()
	if res.Outcome != DriveComplete {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	if got := f.attempts["Implement core"]; got != 2 {
		t.Fatalf("the agent ran %d times, want 2: the hollow test goes back once", got)
	}
}

// The weak-command label cannot make a hollow test advisory: when the
// criterion it names runs tests and the change set writes a test file, the
// finding stays blocking as verify_hollow. A weak grep criterion beside it is
// still advisory (run 7: AC-1 ran go test, AC-2 was the weak grep).
func TestWeakCommandLabelCannotHideAHollowTest(t *testing.T) {
	acs := []domain.AcceptanceCriterion{
		{Metric: "tests", Target: "pass", Condition: "c", Verify: "go test ./...", VerifyKind: domain.VerifyCommand},
		{Metric: "cases", Target: "present", Condition: "c", Verify: "check-crit", VerifyKind: domain.VerifyCommand},
	}
	for _, tc := range []struct {
		name      string
		criterion string
		attempts  int
	}{
		{"names the go test criterion", "criterion 1", 2},
		{"names the grep criterion", "criterion 2", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAPFixCriteria(t, config.AutopilotConfig{}, []string{"Implement core"}, nil, acs)
			f.agent = func(_ string, _ int, workRoot string) {
				_ = os.WriteFile(filepath.Join(workRoot, "reverse_test.go"), []byte("package x\n"), 0o644)
			}
			req, _ := f.db.ListRequirements(t.Context(), f.iniID)
			f.fp.EnqueueResponse("change_set_review", blockingReview(categoryVerifyWeakCommand,
				req[0].Code+" "+tc.criterion+"'s verify command does not check the ASCII case"))
			if res := f.drive(); res.Outcome != DriveComplete {
				t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
			}
			if got := f.attempts["Implement core"]; got != tc.attempts {
				t.Fatalf("the agent ran %d times, want %d", got, tc.attempts)
			}
		})
	}
}
