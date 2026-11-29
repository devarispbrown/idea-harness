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

// Agent output reaches the terminal through last_run and park reasons; it must
// not carry escape sequences that retitle the window or clear the screen.
func TestTermSafeDropsEscapes(t *testing.T) {
	in := "ok\x1b]0;pwned\x07 \x1b[2J\x1b[31mred\x1b[0m\rbell\x07\u009b\x9b done\ttab\nnext"
	got := termSafe(in)
	if strings.ContainsAny(got, "\x1b\x07\r\u009b\ufffd") || strings.Contains(got, "pwned") {
		t.Fatalf("termSafe(%q) = %q", in, got)
	}
	if got != "ok redbell done\ttab\nnext" {
		t.Fatalf("termSafe kept the wrong text: %q", got)
	}
}
