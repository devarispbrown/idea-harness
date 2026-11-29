package review

import (
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// bashOnlyCases pairs a command with whether BashOnlySyntax flags it. The run-5
// real-model plan wrote the first one; dash fails it with
// `Syntax error: "(" unexpected`.
var bashOnlyCases = []struct {
	cmd  string
	flag bool
}{
	{`grep -q 'func TestReverseMultibyte' <(find . -name '*_test.go' -print -exec cat {} +)`, true},
	{`diff <(sort a) <(sort b)`, true},
	{`tee >(wc -l) < f`, true},
	{`[[ -f go.mod ]] && go test ./...`, true},
	{`go build ./... && [[ -f x ]]`, true},
	{`(( 1 + 1 ))`, true},
	{`grep -q x <<< "$v"`, true},
	{`go test ./... |& tee out`, true},
	{`go test ./... &> out`, true},
	{`arr=(a b) && echo ok`, true},
	{`function f { true; }; f`, true},
	{`source ./env.sh && go test ./...`, true},

	{`go test ./... -run '^TestReverse(ASCII|Empty|Multibyte)$' -count=1`, false},
	{`grep -R -q 'func Reverse(s string) string' --include='*.go' .`, false},
	{`go test ./... 2>&1`, false},
	{`test "$((1 + 2))" = 3`, false},
	{`echo '[[ <(x) ]]' && echo "a <(b)"`, false},
	{`find . \( -name '*.go' \) -print`, false},
	{`[ -f go.mod ] && go vet ./...`, false},
	{`echo source of truth`, false},
	{`(cd sub && go test ./...)`, false},
	{`x=1 go test ./...`, false},
	{`go test -run "A|B" ./... >/dev/null 2>&1`, false},
	{`if [[ -f go.mod ]]; then go test ./...; fi`, true},
	{`test -f x && if true; then [[ -n a ]]; fi`, true},
	{`[ a == a ] && go test ./...`, true},
	{"cat <<'EOF' > t.js\nfunction f() {}\n[[ x ]]\nEOF\ngo test ./...", false},
	{"cat <<EOF > t\n<(x)\nEOF\ndiff <(a) b", true},
	{`go test ./x # see <(y) and [[ z ]]`, false},
	{`((cd a && make) || exit 1)`, false},
	{`case x in a) echo a;; esac`, false},
	{`{ go test ./...; } && echo ok`, false},
	{`echo functional && echo sources`, false},
	{`go test -ldflags=-X=a ./...`, false},
	{`[ "$a" = "$b" ]`, false},
	{`echo a#b`, false},
}

func TestBashOnlySyntax(t *testing.T) {
	for _, tc := range bashOnlyCases {
		if got := BashOnlySyntax(tc.cmd); (got != "") != tc.flag {
			t.Errorf("BashOnlySyntax(%q) = %q, want flagged=%v", tc.cmd, got, tc.flag)
		}
	}
}

func TestVerifyShellChecksBlocksTheCriterion(t *testing.T) {
	reqs := []domain.Requirement{{ID: "r1", Code: "REQ-1", AcceptanceCriteria: []domain.AcceptanceCriterion{
		{Metric: "m", Target: "t", Condition: "c", Verify: "go test ./...", VerifyKind: domain.VerifyCommand},
		{Metric: "m", Target: "t", Condition: "c", Verify: bashOnlyCases[0].cmd, VerifyKind: domain.VerifyCommand},
	}}}
	fs := VerifyShellChecks("ini", reqs)
	if len(fs) != 1 {
		t.Fatalf("want one finding, got %+v", fs)
	}
	f := fs[0]
	if f.Category != VerifyNotPOSIX || f.Advisory || !f.Severity.Blocking() || f.TargetID != "r1" {
		t.Fatalf("finding must block on the requirement: %+v", f)
	}
	if blocked, _ := EvaluateApproval(fs); !blocked {
		t.Fatal("a bash-only verify command must block PRD approval")
	}
}
