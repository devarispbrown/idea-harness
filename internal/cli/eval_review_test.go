package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The planted-defect suite through the CLI: the progress line reports recall,
// and the report carries the reviewer sections.
func TestEvalCommandReviewSuite(t *testing.T) {
	var out, errb bytes.Buffer
	err := Run([]string{"eval", "--suite", "review", "--case", "off-by-one-page", "--case", "clean-clamp",
		"--baseline", filepath.Join("..", "eval", "testdata", "baseline-review-scripted.json")}, &out, &errb)
	if err != nil {
		t.Fatalf("eval: %v\nstderr:\n%s\nstdout:\n%s", err, errb.String(), out.String())
	}
	if !strings.Contains(errb.String(), "caught 1/1 planted defect(s), 0 false positive(s)") {
		t.Errorf("the progress line must report recall:\n%s", errb.String())
	}
	if !strings.Contains(out.String(), "Reviewer recall by defect class") {
		t.Errorf("report:\n%s", out.String())
	}
}

// A baseline that can never be compared with the run is refused before the
// run starts -- nothing is spent and nothing is written.
func TestEvalCommandRefusesAnUncomparableBaselineBeforeRunning(t *testing.T) {
	jsonOut := filepath.Join(t.TempDir(), "r.json")
	for name, args := range map[string][]string{
		"no case in common": {"eval", "--case", "todo-cli", "--baseline", filepath.Join("..", "eval", "testdata", "baseline-review-scripted.json")},
		"scripted baseline, real model": {"eval", "--case", "todo-cli", "--model", "ollama/x",
			"--baseline", filepath.Join("..", "eval", "testdata", "baseline-scripted.json")},
	} {
		var out, errb bytes.Buffer
		err := Run(append(args, "--json-out", jsonOut), &out, &errb)
		if err == nil || !strings.Contains(err.Error(), "--baseline") {
			t.Errorf("%s: want a --baseline error, got %v", name, err)
		}
		if strings.Contains(errb.String(), "→") {
			t.Errorf("%s: a case ran before the baseline was refused:\n%s", name, errb.String())
		}
		if _, err := os.Stat(jsonOut); err == nil {
			t.Errorf("%s: a report was written", name)
		}
	}
}
