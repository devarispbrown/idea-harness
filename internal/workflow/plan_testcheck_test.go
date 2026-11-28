package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

func testReq(verify string) domain.Requirement {
	return domain.Requirement{ID: "r1", Code: "REQ-1", Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{{Metric: "m", Target: "t", Condition: "c", Verify: verify, VerifyKind: domain.VerifyCommand}}}
}

func TestVerifyTestFindings(t *testing.T) {
	repoWith := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoWith, "a_test.go"), []byte("package a\n\nfunc TestReverse(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	impl := func(title, stmt string) map[string][]domain.Task {
		return map[string][]domain.Task{"r1": {{Title: title, Statement: stmt}}}
	}
	cases := []struct {
		name   string
		root   string
		verify string
		tasks  map[string][]domain.Task
		want   bool
	}{
		{"flags a missing test", empty, "go test ./... -run '^TestReverse$'", impl("Implement Reverse", "Unicode-safe"), true},
		{"flags the = form and alternation", empty, `go test ./... -run="^(TestA|TestB)$"`, impl("Implement it", "code"), true},
		{"test exists in repo", repoWith, "go test ./... -run '^TestReverse$'", impl("Implement Reverse", "code"), false},
		{"task title mentions tests", empty, "go test ./... -run '^TestReverse$'", impl("Implement Reverse with tests", "code"), false},
		{"task statement names the test", empty, "go test ./... -run '^TestReverse$'", impl("Implement Reverse", "Add TestReverse"), false},
		{"no -run flag", empty, "go test ./...", impl("Implement Reverse", "code"), false},
		{"not a go test at all", empty, "test -f hello.txt", impl("x", "y"), false},
		{"no implementing task is another check's job", empty, "go test -run TestX", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := verifyTestFindings(tc.root, []domain.Requirement{testReq(tc.verify)}, tc.tasks)
			if (len(got) == 1) != tc.want || len(got) > 1 {
				t.Fatalf("findings = %+v, want flagged=%v", got, tc.want)
			}
			if tc.want {
				f := got[0]
				if !f.Advisory || f.Category != VerifyTestMissing || f.Severity.Blocking() {
					t.Fatalf("must be advisory and non-blocking: %+v", f)
				}
				if !strings.Contains(f.Evidence, tc.verify) {
					t.Fatalf("evidence does not name the command: %q", f.Evidence)
				}
			}
		})
	}
}

// Through the engine's plan checks: the finding appears and never blocks.
func TestDeterministicPlanChecksFlagsAMissingTest(t *testing.T) {
	eng, db, iniID, _, _ := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "m", Target: "t", Condition: "c", Verify: "go test ./... -run '^TestReverse$'", VerifyKind: domain.VerifyCommand},
	}, passingSandbox)
	_ = db
	var got *domain.Finding
	for _, f := range eng.deterministicPlanChecks(context.Background(), iniID) {
		if f.Category == VerifyTestMissing {
			f := f
			got = &f
		}
	}
	if got == nil || !got.Advisory {
		t.Fatalf("want an advisory %s finding, got %+v", VerifyTestMissing, got)
	}
}
