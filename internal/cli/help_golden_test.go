package cli

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite testdata golden files")

// maxTopLevelCommands is AC-13: `idea help` lists 27 or fewer top-level
// commands. The core loop is new, run or watch, inbox and resolve, release.
const maxTopLevelCommands = 27

// TestHelpGolden locks `idea help` and asserts how many top-level commands it
// lists. The count is computed from the command table, not grepped from the
// text, so a row that wraps or a sub-command row cannot fake it.
//
// cli.go's inHelp field carries a comment saying it exists so help output "stays
// byte-for-byte what it has always been" -- but nothing enforced that, and this
// round changes it twice: `idea init` gained a directory argument, and `verify`
// advertises --fail/--waive. An invariant asserted only in a comment is not an
// invariant, so it gets a golden file. Run with -update-golden to accept a
// deliberate change.
func TestHelpGolden(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	initColor(&bytes.Buffer{})

	t.Run("top-level count", func(t *testing.T) {
		st := config.NewExperimentalState(config.ExperimentalConfig{}, nil)
		if n := topLevelCount(st); n > maxTopLevelCommands {
			t.Errorf("`idea help` lists %d top-level commands, want at most %d", n, maxTopLevelCommands)
		}
		// The core loop must be in the default list.
		var out bytes.Buffer
		usageFor(&out, st)
		for _, want := range []string{"new ", "run ", "watch ", "inbox ", "resolve ", "release "} {
			if !strings.Contains(out.String(), "\n  "+want) {
				t.Errorf("the core-loop command %q is missing from `idea help`", want)
			}
		}
	})

	var out bytes.Buffer
	usage(&out)

	golden := filepath.Join("testdata", "help.txt")
	if *updateGolden {
		if err := os.WriteFile(golden, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", golden)
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run: go test ./internal/cli -update-golden)", err)
	}
	if got := out.String(); got != string(want) {
		t.Errorf("`idea help` changed.\n--- want ---\n%s\n--- got ---\n%s\n"+
			"If deliberate: go test ./internal/cli -update-golden", want, got)
	}
}
