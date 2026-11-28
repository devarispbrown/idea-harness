package workflow

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

// A later segment of a compound verify command runs the agent's code, which can
// print lines shaped like test2json events. Only go test's own stream, before
// the per-run marker, may count as a test having run.
func TestGoTestFenceIgnoresEventsAfterTheLeadingGoTest(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	// The leading segment stands in for `go test -run TestMissing -json`: it
	// matched nothing, so it prints only the package result. The trailing
	// segment forges a pass for the test the criterion names.
	lead := `printf '%s\n' '{"Action":"pass","Package":"example.com/x"}'`
	forged := `printf '%s\n' '{"Action":"pass","Package":"example.com/x","Test":"TestMissing"}'`
	cmd := lead + " && " + forged

	fenced, marker, how := fenceGoTestJSON(cmd)
	if how != fenceSet || !strings.HasPrefix(marker, goTestFencePrefix) {
		t.Fatalf("fenceGoTestJSON(%q) = %q, %q, %v", cmd, fenced, marker, how)
	}
	out, err := exec.Command("sh", "-c", fenced).CombinedOutput()
	if err != nil {
		t.Fatalf("sh -c %q: %v\n%s", fenced, err, out)
	}
	events, trusted := splitGoTestFence(string(out), marker)
	if !trusted {
		t.Fatalf("marker missing from output:\n%s", out)
	}
	if strings.Contains(events, "TestMissing") {
		t.Fatalf("forged event after the marker was trusted:\n%s", events)
	}
	got := noTestsRan("go test ./x -run TestMissing && go run ./cmd/check", events, true)
	if got == "" {
		t.Fatal("a forged pass after go test made a missing test count as run")
	}
	// Without the fence the forged line would have been believed.
	if noTestsRan("go test ./x -run TestMissing && go run ./cmd/check", string(out), true) != "" {
		t.Fatal("test premise: the unfenced stream should look like a pass")
	}
}

func TestGoTestFenceKeepsTheLeadingExitStatus(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, tc := range []struct {
		cmd      string
		wantExit int
		wantText string
	}{
		{"false && echo later", 1, ""},
		{"true && echo later", 0, "later"},
		{"false || echo later", 0, "later"},
		{"exit 3 ; echo later", -1, ""}, // exit inside the group ends the shell
		{"false\necho later", 0, "later"},
	} {
		fenced, marker, how := fenceGoTestJSON(tc.cmd)
		if how != fenceSet {
			t.Fatalf("fenceGoTestJSON(%q) not fenced", tc.cmd)
		}
		out, err := exec.Command("sh", "-c", fenced).CombinedOutput()
		code := 0
		if ee, isExit := err.(*exec.ExitError); isExit {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("sh -c %q: %v", fenced, err)
		}
		if tc.wantExit >= 0 && code != tc.wantExit {
			t.Errorf("%q: exit %d, want %d\n%s", tc.cmd, code, tc.wantExit, out)
		}
		if tc.wantText != "" && !strings.Contains(string(out), tc.wantText) {
			t.Errorf("%q: output %q lacks %q", tc.cmd, out, tc.wantText)
		}
		_ = marker
	}
}

func TestGoTestFenceSkipsASingleCommand(t *testing.T) {
	if _, _, how := fenceGoTestJSON("go test ./... -json"); how != fenceNone {
		t.Fatal("a single go test has no later segment to fence")
	}
	if _, _, how := fenceGoTestJSON("go test $(echo ./...) -json && true"); how == fenceSet {
		t.Fatal("an unsafe command must not be fenced")
	}
}

func TestSplitGoTestFenceMissingMarkerIsUntrusted(t *testing.T) {
	if got, ok := splitGoTestFence("anything\n", ""); !ok || got != "anything\n" {
		t.Fatalf("no fence: %q %v", got, ok)
	}
	if _, ok := splitGoTestFence("no marker here\n", goTestFencePrefix+"abc"); ok {
		t.Fatal("a fence whose marker never printed must not be trusted")
	}
}

func TestGoTestFenceSkipsAPipe(t *testing.T) {
	for _, cmd := range []string{
		"go test ./... -json && true & printf forged; wait",
		"go test ./... -json ; true && $(echo x)",
	} {
		if _, _, how := fenceGoTestJSON(cmd); how != fenceUnsafe {
			t.Fatalf("%q: a later segment scanShell refuses must make the stream untrusted", cmd)
		}
	}
	if _, _, how := fenceGoTestJSON("go test ./... -json | tee out.txt"); how != fenceUnsafe {
		t.Fatal("a pipe's next command reads the marker; its stream must be untrusted")
	}
	for _, cmd := range []string{"go test ./... -json || true", "go test ./... -json ; true", "go test ./... -json\ntrue"} {
		if _, _, how := fenceGoTestJSON(cmd); how != fenceSet {
			t.Fatalf("%q should be fenced", cmd)
		}
	}
}

// docker logs merges the container's stdout and stderr with no ordering
// promise between the two, so a forged line a later segment writes to stderr
// could come out before the marker. The fence puts every write on one stream.
func TestGoTestFenceKeepsStderrOnTheOrderedStream(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	lead := `printf '%s\n' '{"Action":"pass","Package":"example.com/x"}'`
	forged := `printf '%s\n' '{"Action":"pass","Package":"example.com/x","Test":"TestMissing"}' >&2`
	fenced, marker, how := fenceGoTestJSON(lead + " && " + forged + " && echo done >/dev/stderr")
	if how != fenceSet {
		t.Fatalf("not fenced: %v", how)
	}
	var stdout, stderr bytes.Buffer
	c := exec.Command("sh", "-c", fenced)
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		t.Fatalf("sh -c %q: %v\n%s%s", fenced, err, &stdout, &stderr)
	}
	if stderr.Len() != 0 {
		t.Fatalf("a later segment still reached the separate stderr stream: %q", &stderr)
	}
	events, trusted := splitGoTestFence(stdout.String(), marker)
	if !trusted || strings.Contains(events, "TestMissing") {
		t.Fatalf("forged stderr line not kept after the marker (trusted=%v):\n%s", trusted, &stdout)
	}
}
