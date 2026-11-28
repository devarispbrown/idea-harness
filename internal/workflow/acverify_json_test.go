package workflow

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/gotest"
)

// A go test -json stream for two packages: m/a has TestA (passes), m/b has no
// test files. Later segments' plain output (the `?` line, a grep message) is
// mixed into the same stream, as it is when the sandbox joins stdout/stderr.
const (
	jsonSkipB = `{"Action":"start","Package":"m/b"}` + "\n" +
		`{"Action":"output","Package":"m/b","Output":"?   \tm/b\t[no test files]\n"}` + "\n" +
		`{"Action":"skip","Package":"m/b"}` + "\n"
	jsonPassA = `{"Action":"run","Package":"m/a","Test":"TestA"}` + "\n" +
		`{"Action":"pass","Package":"m/a","Test":"TestA"}` + "\n" +
		`{"Action":"pass","Package":"m/a"}` + "\n"
	// -run Nope matches nothing anywhere: go prints warnings and passes packages.
	jsonNothingRan = `{"Action":"output","Package":"m/a","Output":"testing: warning: no tests to run\n"}` + "\n" +
		`{"Action":"pass","Package":"m/a"}` + "\n" + jsonSkipB
)

// TestVerifyJSONInsertion: -json goes into the leading simple `go test`
// segment only, and the verify runs through the sandbox as such. A compound
// command used to get it appended to the END ("... grep -q x . -json"), which
// failed the criterion in every round and parked a real run.
func TestVerifyJSONInsertion(t *testing.T) {
	compound := `go test ./... && grep -R -q 'héllo, 世界' --include='*_test.go' . && grep -R -q '""' --include='*_test.go' .`
	compoundWant := `go test ./... -json && grep -R -q 'héllo, 世界' --include='*_test.go' . && grep -R -q '""' --include='*_test.go' .`
	for _, tc := range []struct {
		name, cmd, want, out string
		blocked              bool
		after                string // printed by later segments, after the fence marker
	}{
		{"a fenced command whose marker never came out", "go test ./... && true",
			"go test ./... -json && true", jsonPassA, true, "nomarker"},
		{"go test redirected, a later segment prints its stream", "go test -run TestNope ./... > out.txt && cat out.txt",
			"go test -run TestNope ./... > out.txt -json && cat out.txt", "", true, jsonNothingRan},
		{"a single redirected go test shows nothing ran", "go test -run TestNope ./... > out.txt",
			"go test -run TestNope ./... > out.txt -json", "", true, ""},
		{"a later segment forges a pass for the named test", "go test -run TestNope ./... && go run ./cmd/check",
			"go test -run TestNope ./... -json && go run ./cmd/check", jsonNothingRan, true,
			`{"Action":"pass","Package":"m/a","Test":"TestNope"}` + "\n"},
		{"real-run command, a package without tests", compound, compoundWant,
			jsonPassA + jsonSkipB + "?   \tm/b\t[no test files]\n", false, ""},
		{"-run TestA passes in one package", "go test -run TestA ./... && true", "go test -run TestA ./... -json && true",
			jsonPassA + jsonSkipB + "testing: warning: no tests to run\n", false, ""},
		{"-run Nope ran nothing anywhere", "go test -run Nope ./... && true", "go test -run Nope ./... -json && true",
			jsonNothingRan, true, ""},
		{"simple, nothing ran", "go test ./... -run X", "go test ./... -run X -json", jsonNothingRan, true, ""},
		{"quoted pipe is simple", "go test -run 'A|B' ./...", "go test -run 'A|B' ./... -json", jsonNothingRan, true, ""},
		{"quoted && is simple", `go test -run "A&&B" ./...`, `go test -run "A&&B" ./... -json`, jsonNothingRan, true, ""},
		{"a pipe cannot confirm a test ran", "go test ./... | tee out.txt", "go test ./... -json | tee out.txt", jsonPassA, true, ""},
		{"a CRLF command runs with plain newlines and is fenced", "go test -run TestA ./...\r\ntrue",
			"go test -run TestA ./... -json \ntrue", jsonPassA, false, ""}, // unfence joins with a space
		{"2>&1 stays simple", "go test ./... 2>&1", "go test ./... 2>&1 -json", jsonPassA, false, ""},
		{"-args takes -json before it", "go test ./... -args -v", "go test ./... -json -args -v", jsonPassA, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, iniID, _, sb := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
				{Metric: "m", Target: "1", Condition: "c", Verify: tc.cmd, VerifyKind: domain.VerifyCommand},
			}, func(cmd string) (string, int) {
				if m := fenceRe.FindStringSubmatch(cmd); m != nil {
					if tc.after == "nomarker" {
						return tc.out, 0
					}
					return tc.out + m[2] + "\n" + tc.after, 0
				}
				return tc.out + tc.after, 0
			})
			cs, err := eng.Execute(context.Background(), iniID)
			if err != nil {
				t.Fatal(err)
			}
			ran := false
			for _, c := range sb.ranCommands() {
				ran = ran || unfence(c) == tc.want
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

// fenceRe matches fenceGoTestJSON's wrapper: the leading segment, the marker,
// and the rest of the command.
var fenceRe = regexp.MustCompile(`(?s)^exec 2>&1; \{ (.*); __ih_rc=\$\?; printf '%s\\n' '(` + goTestFencePrefix + `[0-9a-f]+)'; \(exit \$__ih_rc\); \} (.*)$`)

// unfence is cmd as written before fenceGoTestJSON wrapped its leading segment.
func unfence(cmd string) string {
	if m := fenceRe.FindStringSubmatch(cmd); m != nil {
		return m[1] + " " + m[3]
	}
	return cmd
}

// Commands that are not a simple go test at the front reach the sandbox as written.
func TestVerifyJSONLeftAlone(t *testing.T) {
	for _, cmd := range []string{
		"grep -q x . && go test ./...",
		"make test",
		"go test ./... # why",
		"go test ./... \\",
		"go test $(go list ./...)",
		"go test ./... -json",
	} {
		if got, ok := injectGoTestJSON(cmd); ok || got != cmd {
			t.Errorf("injectGoTestJSON(%q) = %q, %v; want it unchanged", cmd, got, ok)
		}
	}
}

func TestIsSimpleShellCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"go test ./...":            true,
		"go test -run 'A|B' ./...": true,
		`go test -run "a;b" ./...`: true,
		`go test a\;b`:             true,
		"go test ./... 2>&1":       true,
		"go test ./... > out.txt":  true,
		"go test ./... >> out":     true,
		"go test ./... < in":       true,
		"go test ./... 2>&1 >&2":   true,
		"go test ./... && true":    false,
		"go test ./... || true":    false,
		"go test ./...; true":      false,
		"go test ./... | cat":      false,
		"go test ./... &":          false,
		"go test ./... &> out":     false,
		"go test $(echo x)":        false,
		"go test `echo x`":         false,
		"go test ./...\ntrue":      false,
		`go test "$(echo x)"`:      false,
		`go test 'unterminated`:    false,
		"go test ./... # comment":  false,
		"go test './...#x'":        true,
		"go test ./... \\":         false,
		"go test (./...)":          false,
	} {
		if got := isSimpleShellCommand(cmd); got != want {
			t.Errorf("isSimpleShellCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
	if !isGoTestCommand("go test ./... && true") || isGoTestCommand("true && go test ./...") || !isGoTestCommand("go test ./...") {
		t.Error("isGoTestCommand is about the leading simple segment")
	}
}

// The parser skips every line of a mixed stream that is not an event, and
// finds the events among them.
func TestGoTestParserSkipsLaterSegmentOutput(t *testing.T) {
	mixed := "image: x\n" + jsonPassA + "grep: some/file: No such file or directory\n{not json\n" + jsonSkipB + "done\n"
	if !gotest.LooksLikeJSON(mixed) {
		t.Fatal("mixed stream not recognised")
	}
	rs := gotest.Results(mixed)
	if len(rs) != 1 || rs[0].Name != "TestA" || rs[0].Status != "passed" {
		t.Fatalf("Results = %+v", rs)
	}
	if got := noTestsRan("go test ./... && true", mixed, true); got != "" {
		t.Fatalf("noTestsRan = %q on a stream where TestA passed", got)
	}
	if got := noTestsRan("go test -run Nope ./... && true", jsonNothingRan+"grep: x\n", true); !strings.Contains(got, "no tests ran") {
		t.Fatalf("noTestsRan = %q, want no tests ran", got)
	}
}

// Text path: "[no test files]" for some packages next to an ok for another is a
// pass; with nothing passing it is still "no tests ran".
func TestNoTestsRanTextNeedsNothingPassed(t *testing.T) {
	passed := "?   \tm/b\t[no test files]\nok  \tm/a\t0.01s\n"
	if got := noTestsRan("make test", passed, false); got != "" {
		t.Fatalf("a package passed, got %q", got)
	}
	verbose := "?   \tm/b\t[no test files]\n--- PASS: TestA (0.00s)\n"
	if got := noTestsRan("make test", verbose, false); got != "" {
		t.Fatalf("--- PASS present, got %q", got)
	}
	if got := noTestsRan("make test", "?   \tm/b\t[no test files]\n", false); got == "" {
		t.Fatal("nothing passed and no tests ran must still fail")
	}
	if got := noTestsRan("go test -run Nope ./...", "ok  \tm/a\t0.01s [no tests to run]\n", false); got == "" {
		t.Fatal("an ok line that says no tests to run is not a pass")
	}
}
