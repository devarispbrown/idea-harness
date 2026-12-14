package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/executor"
)

type errCheckSandbox struct {
	err    error
	stderr string
}

func (s *errCheckSandbox) Run(context.Context, executor.RunOptions) (string, string, int, error) {
	return "", s.stderr, -1, s.err
}

// A check that cannot start its sandbox is an environment problem, not the
// host_exec security deny it used to be reported as: it says Docker is not
// running, names the fix, and carries its own code (config audit P2-9).
func TestCheckCommandDockerDownIsNotHostExec(t *testing.T) {
	eng, _, iniID := newExecuteFixture(t)
	eng.cfg.Check.Image = "golang:1.25"
	eng.checkSandbox = func(string) sandboxRunner {
		return &errCheckSandbox{
			err:    errors.New("executor: sandbox start: exit status 1"),
			stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?",
		}
	}
	cs := &domain.ChangeSet{ID: "cs-1", InitiativeID: iniID}
	f := eng.checkCommand(context.Background(), cs, t.TempDir(), "build", "build_cmd", "build/type-check passes", "go build ./...", detectedCommand{}, nil)
	if f.Code != domain.DenyCodeSandboxUnavailable {
		t.Fatalf("code = %q, want %q", f.Code, domain.DenyCodeSandboxUnavailable)
	}
	if !strings.Contains(f.Finding, "Docker is not running") || !strings.Contains(f.Recommendation, "start Docker") {
		t.Errorf("finding = %q, recommendation = %q", f.Finding, f.Recommendation)
	}
	if !apHardStops[f.Code] {
		t.Error("an unavailable sandbox must still stop the run (fail closed)")
	}

	// Anything else that fails the launch is "sandbox unavailable", same code.
	eng.checkSandbox = func(string) sandboxRunner { return &errCheckSandbox{err: errors.New("pull access denied")} }
	f = eng.checkCommand(context.Background(), cs, t.TempDir(), "build", "build_cmd", "build/type-check passes", "go build ./...", detectedCommand{}, nil)
	if f.Code != domain.DenyCodeSandboxUnavailable || !strings.Contains(f.Finding, "sandbox unavailable") {
		t.Errorf("other launch failure: code=%q finding=%q", f.Code, f.Finding)
	}
}
