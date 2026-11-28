package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestInitNewHint: the next-step line names --autopilot only where init turned
// autopilot on.
func TestInitNewHint(t *testing.T) {
	write := func(yaml string) string {
		root := t.TempDir()
		dir := filepath.Join(root, ".idea-harness")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "harness.yaml"), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	if got := initNewHint(write("autopilot:\n  enabled: true\n")); got != ` "<your idea>" --autopilot` {
		t.Fatalf("autopilot on: hint = %q", got)
	}
	if got := initNewHint(write("network: disabled\n")); got != ` "<your idea>"` {
		t.Fatalf("autopilot off: hint = %q", got)
	}
}
