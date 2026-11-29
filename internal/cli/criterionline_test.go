package cli

import (
	"strings"
	"testing"
)

func TestCriterionLineShowsTheLastRun(t *testing.T) {
	cr := cliAPCriterion{Status: "unverified", Command: "grep -q x <(cat f)"}
	if got := criterionLine(cr); !strings.Contains(got, "(not run)") {
		t.Fatalf("never ran: %q", got)
	}
	cr.LastRun = &struct {
		ChangeSet string `json:"change_set"`
		Passed    bool   `json:"passed"`
		ExitCode  int    `json:"exit_code"`
		Line      string `json:"line"`
	}{ChangeSet: "CHG-2", ExitCode: 2, Line: `sh: 1: Syntax error: "(" unexpected`}
	got := criterionLine(cr)
	for _, w := range []string{"exit 2 on CHG-2", "Syntax error"} {
		if !strings.Contains(got, w) {
			t.Fatalf("failed run lacks %q: %q", w, got)
		}
	}
	if strings.Contains(got, "not run") {
		t.Fatalf("a command that ran is shown as not run: %q", got)
	}
	cr.LastRun.Passed, cr.LastRun.ExitCode, cr.LastRun.Line = true, 0, ""
	if got := criterionLine(cr); !strings.Contains(got, "exit 0 on CHG-2, not applied") {
		t.Fatalf("passed run: %q", got)
	}
}
