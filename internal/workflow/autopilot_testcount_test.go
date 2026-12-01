package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// Run 16 merged six new test functions and the report said "test count: not
// measured", because nothing counted them. The report now counts test
// functions added minus removed across the applied change sets.
func TestAutopilotReportTestCountDelta(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"Add core", "Rework core"}, map[string][]string{"Rework core": {"Add core"}})
	src := map[string]string{
		"Add core":    "package core\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestB(t *testing.T) {}\n",
		"Rework core": "package core\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestB(t *testing.T) {}\n\nfunc TestC(t *testing.T) {}\n\nfunc TestD(t *testing.T) {}\n",
	}
	f.agent = func(title string, _ int, root string) {
		if err := os.WriteFile(filepath.Join(root, "core_test.go"), []byte(src[title]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	// +2 (TestA, TestB), then +2 (TestC, TestD). Removal is unit-tested in
	// internal/review: removing a Go test parks on the suppression gate here.
	rep := f.report()
	if d := rep.Hotspots.TestCountDelta; d == nil || *d != 4 {
		t.Fatalf("hotspots test count delta = %v, want 4", d)
	}
	if d := rep.TestCountDelta; d == nil || *d != 4 {
		t.Fatalf("report test count delta = %v, want 4", d)
	}
}

// TestReviewVerifyCommandKeepsEveryLine is real run 17: a verify command whose
// expected output spans two lines reached the reviewer cut after the first, and
// was reported as a weak command "truncated mid-string".
func TestReviewVerifyCommandKeepsEveryLine(t *testing.T) {
	multi := "test \"$(go run ./cmd/todo --pending a b c)\" = \"2 b\n3 c\""
	got := reviewVerifyCommand(multi)
	if !strings.Contains(got, multi) || !strings.Contains(got, "```") {
		t.Fatalf("reviewVerifyCommand(multi-line) = %q; want the whole command, fenced", got)
	}
	// A backtick run in the command gets a longer fence, so it cannot close it.
	if got := reviewVerifyCommand("echo ```x```\ntrue"); !strings.Contains(got, "````\necho") {
		t.Fatalf("reviewVerifyCommand(backticks) = %q; want a four-backtick fence", got)
	}
	if got := reviewVerifyCommand("  go test ./...  "); got != "go test ./..." {
		t.Fatalf("reviewVerifyCommand(one line) = %q", got)
	}
}
