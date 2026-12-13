package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/executor"
)

// waitCheckSandbox blocks until the check's context ends, as a hung build does.
type waitCheckSandbox struct{}

func (waitCheckSandbox) Run(ctx context.Context, _ executor.RunOptions) (string, string, int, error) {
	<-ctx.Done()
	return "", "", -1, ctx.Err()
}

// The check's own timeout is the code's failure, not a missing sandbox; and an
// image without sh is not "Docker is not running".
func TestCheckCommandTimeoutAndMissingShAreNotDockerDown(t *testing.T) {
	eng, _, iniID := newExecuteFixture(t)
	eng.cfg.Check.Image = "golang:1.25"
	eng.cfg.CheckTimeoutSeconds = 1
	eng.checkSandbox = func(string) sandboxRunner { return waitCheckSandbox{} }
	cs := &domain.ChangeSet{ID: "cs-1", InitiativeID: iniID}
	f := eng.checkCommand(context.Background(), cs, t.TempDir(), "tests", "test_cmd", "tests pass", "go test ./...", detectedCommand{}, nil)
	if f.Code == domain.DenyCodeSandboxUnavailable || !strings.Contains(f.Evidence, "timed out") {
		t.Fatalf("a check that timed out: code=%q finding=%q evidence=%q", f.Code, f.Finding, f.Evidence)
	}

	eng.checkSandbox = func(string) sandboxRunner {
		return &errCheckSandbox{err: errors.New("exit status 127"), stderr: `OCI runtime exec failed: exec: "sh": executable file not found in $PATH`}
	}
	f = eng.checkCommand(context.Background(), cs, t.TempDir(), "build", "build_cmd", "build/type-check passes", "go build ./...", detectedCommand{}, nil)
	if strings.Contains(f.Finding, "Docker is not running") {
		t.Fatalf("an image with no sh was reported as Docker down: %q", f.Finding)
	}
}
