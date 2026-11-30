package review

import (
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

func TestSourceGrepOnly(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		flag bool
	}{
		{"grep -q 'todo.Item{' cmd/todo/main.go", true}, // real run 13
		{"grep -q 'time.Now' cmd/todo/main.go", true},
		{"grep -q Shuffle todo/todo.go && grep -q Sample todo/todo.go", true},
		{"! grep -q panic todo/todo.go", true},
		{"rg -q 'func Add' todo/todo.go", true},
		{"go run ./cmd/todo next | grep -Eq '^[0-9]+ '", false}, // behavior
		{"go test -run TestX ./todo", false},
		{"grep -q '## Usage' README.md", false}, // docs, not source
		{"go build ./... && grep -q Priority todo/todo.go", false},
		{"grep -q x $(ls *.go)", false},
		{"grep -c TODO todo/todo.go > /tmp/n", false},
		{"", false},
		// Review: spellings a model writes that must still be caught.
		{"grep -qE 'Shuffle|Sample' todo/todo.go", true},
		{"grep -q 'List<T>' src/list.ts", true},
		{"grep -q '`json:\"id\"`' item.go", true},
		{"grep -q Item main.go 2>/dev/null", true},
		{"grep -q Item main.go && true", true},
		{"cd todo && grep -q Shuffle todo.go", true},
		{"git grep -q Shuffle -- todo/todo.go", true},
		// A pattern ending in .go with no file reads stdin.
		{"grep -q 'main.go'", false},
		{"go run . | grep -q 'main.go'", false},
		{"true", false},
		{"grep -rq Shuffle todo/", true}, // security review: a recursive grep over the repo
		{"rg -q Shuffle .", true},
		{"grep -rq Shuffle /var/log", false},
		{"grep -q Shuffle todo", false},         // not recursive: todo is a file name
		{"grep -rq Shuffle internal.v2/", true}, // security review: a dotted directory
		{"grep -rq 'Usage' docs/", false},
		{"grep -rq ERROR build.log", false},
	} {
		if got := SourceGrepOnly(tc.cmd); (len(got) > 0) != tc.flag {
			t.Errorf("SourceGrepOnly(%q) = %v, want flagged=%v", tc.cmd, got, tc.flag)
		}
	}
}

func TestVerifySourceGrepChecksBlocksTheCriterion(t *testing.T) {
	reqs := []domain.Requirement{{ID: "r1", Code: "REQ-6", AcceptanceCriteria: []domain.AcceptanceCriterion{
		{Metric: "m", Target: "t", Condition: "c", Verify: "go test ./...", VerifyKind: domain.VerifyCommand},
		{Metric: "m", Target: "t", Condition: "c", Verify: "grep -q 'todo.Item{' cmd/todo/main.go", VerifyKind: domain.VerifyCommand},
	}}}
	fs := VerifySourceGrepChecks("ini", reqs)
	if len(fs) != 1 || fs[0].Category != VerifySourceGrep || fs[0].Advisory || !fs[0].Severity.Blocking() || fs[0].TargetID != "r1" {
		t.Fatalf("want one blocking finding on the requirement, got %+v", fs)
	}
	if blocked, _ := EvaluateApproval(fs); !blocked {
		t.Fatal("a source-grep verify command must block PRD approval")
	}
}

func TestVerifyVacuousChecks(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		flag bool
	}{
		{"go test ./... || true", true},
		{"go run ./cmd/todo next | cat", true},
		{"go test ./...; true", true},
		{"go vet ./... ; exit 0", true},
		{"go run . | grep -q 'x'", false},
		{"go test ./... && true", false}, // && true keeps go test's failure
		{"grep -q 'a || true' f.txt", false},
	} {
		reqs := []domain.Requirement{{ID: "r", Code: "REQ-1", AcceptanceCriteria: []domain.AcceptanceCriterion{
			{Metric: "m", Target: "t", Condition: "c", Verify: tc.cmd, VerifyKind: domain.VerifyCommand}}}}
		fs := VerifyVacuousChecks("ini", reqs)
		if (len(fs) == 1) != tc.flag || (tc.flag && (fs[0].Advisory || !fs[0].Severity.Blocking())) {
			t.Errorf("%q: findings %+v, want flagged=%v", tc.cmd, fs, tc.flag)
		}
	}
}
