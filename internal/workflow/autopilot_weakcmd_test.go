package workflow

import (
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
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
