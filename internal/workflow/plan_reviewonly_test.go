package workflow

import (
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

func TestReviewOnlyTaskFinding(t *testing.T) {
	cases := []struct {
		name, title, stmt string
		want              bool
	}{
		{"the real run's task", "Independently verify and harden Unicode reversal",
			"Review the implementation, run the verify commands, and fix only if a defect is found.", true},
		{"plain verify task", "Verify REQ-1", "Run the verify commands.", true},
		{"implementation task", "Implement Reverse", "Add Reverse with unicode support and tests.", false},
		{"verb in the middle", "Add review step to the CLI", "Write the review subcommand.", false},
		{"verify-titled but writes tests", "Verify edge cases", "Add table tests for combining marks and write the fixes.", false},
	}
	for _, tc := range cases {
		_, got := reviewOnlyTaskFinding(domain.Task{Code: "TASK-2", Title: tc.title, Statement: tc.stmt})
		if got != tc.want {
			t.Errorf("%s: flagged = %v, want %v", tc.name, got, tc.want)
		}
	}
	f, _ := reviewOnlyTaskFinding(domain.Task{Code: "TASK-2", Title: "Verify REQ-1", Statement: "Run the verify commands."})
	if !f.Advisory || f.Severity.Blocking() || f.Category != ReviewOnlyTask {
		t.Fatalf("finding must be advisory and non-blocking: %+v", f)
	}
}
