package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestVerifyJSONOnlyForSimpleGoTest: -json is appended only to a single simple
// `go test` invocation. A compound command reaches the sandbox unchanged (the
// real-run failure: "... && grep -q x . -json" made grep fail on -j and parked
// the task), and a simple one still gets -json and the "no tests ran" check.
func TestVerifyJSONOnlyForSimpleGoTest(t *testing.T) {
	compound := `go test ./... && grep -R -q 'héllo, 世界' --include='*_test.go' . && grep -R -q '""' --include='*_test.go' .`
	for _, tc := range []struct {
		name, cmd, want string
		blocked         bool // the sandbox ran nothing, so a -json run must be rejected
	}{
		{"compound unchanged", compound, compound, false},
		{"pipe unchanged", "go test ./... | tee out.txt", "go test ./... | tee out.txt", false},
		{"simple gets -json", "go test ./... -run X", "go test ./... -run X -json", true},
		{"quoted pipe is simple", "go test -run 'A|B' ./...", "go test -run 'A|B' ./... -json", true},
		{"quoted && is simple", `go test -run "A&&B" ./...`, `go test -run "A&&B" ./... -json`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, iniID, _, sb := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
				{Metric: "m", Target: "1", Condition: "c", Verify: tc.cmd, VerifyKind: domain.VerifyCommand},
			}, func(string) (string, int) { return "", 0 })
			cs, err := eng.Execute(context.Background(), iniID)
			if err != nil {
				t.Fatal(err)
			}
			ran := false
			for _, c := range sb.ranCommands() {
				if c == tc.want {
					ran = true
				}
				if strings.HasSuffix(c, " -json") && c != tc.want {
					t.Errorf("unexpected -json command %q", c)
				}
			}
			if !ran {
				t.Fatalf("sandbox never received %q; ran %q", tc.want, sb.ranCommands())
			}
			if rejected := cs.Status == domain.ChangeSetRejected; rejected != tc.blocked {
				t.Fatalf("rejected = %v, want %v (status %s)", rejected, tc.blocked, cs.Status)
			}
		})
	}
}

func TestIsSimpleShellCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"go test ./...":            true,
		"go test -run 'A|B' ./...": true,
		`go test -run "a;b" ./...`: true,
		"go test ./... && true":    false,
		"go test ./... || true":    false,
		"go test ./...; true":      false,
		"go test ./... | cat":      false,
		"go test ./... &":          false,
		"go test $(echo x)":        false,
		"go test `echo x`":         false,
		"go test ./... > out":      false,
		"go test ./... < in":       false,
		"go test ./...\ntrue":      false,
		`go test "$(echo x)"`:      false,
		`go test 'unterminated`:    false,
		`go test a\;b`:             true,
	} {
		if got := isSimpleShellCommand(cmd); got != want {
			t.Errorf("isSimpleShellCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
	if isGoTestCommand("go test ./... && true") || !isGoTestCommand("go test ./...") {
		t.Error("isGoTestCommand must require a simple command")
	}
}
