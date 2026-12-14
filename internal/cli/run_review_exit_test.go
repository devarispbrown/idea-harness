package cli

import (
	"strings"
	"testing"
)

// `idea run` that stops at a change set waiting for review is a gate a person
// opens: exit 5, not 0. `idea next` stops there with 0 (next_test.go).
func TestRunStopsAtReviewWithExit5(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	off := apTestStatus("off", false, nil)
	off["enabled"], off["driven"] = false, false
	f.statusSequence(off)
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/next", map[string]any{"action": "review CHG-1"})
	out, _, err := run(t, "run", "--until-done")
	if err == nil || classify(err).ExitCode != 5 || classify(err).Kind != kindGateUnmet {
		t.Fatalf("idea run at a review = %v, want gate_unmet (exit 5)", err)
	}
	if !strings.Contains(out, "review CHG-1") {
		t.Errorf("output does not name the change set:\n%s", out)
	}
}
