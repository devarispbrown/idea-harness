package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// Run 9: a repeat `idea init` on a project with an ACP agent configured said
// runs write a placeholder. The line names the configured agent instead.
func TestInitAgentLineNamesConfiguredAgent(t *testing.T) {
	root := t.TempDir()
	if got := initAgentLine(root); !strings.Contains(got, "placeholder") {
		t.Fatalf("no config: want the placeholder hint, got %q", got)
	}
	dir := filepath.Join(root, config.Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(y string) {
		if err := os.WriteFile(filepath.Join(dir, "harness.yaml"), []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("executor:\n    kind: acp\n    image: x:1\n    model: anthropic/claude-sonnet-5\n    acp:\n        command: [claude-agent-acp]\n")
	got := initAgentLine(root)
	if strings.Contains(got, "placeholder") || !strings.Contains(got, "acp (anthropic/claude-sonnet-5)") {
		t.Fatalf("acp configured: got %q", got)
	}
	write("executor:\n    kind: internal\n")
	if got := initAgentLine(root); !strings.Contains(got, "placeholder") {
		t.Fatalf("internal: want the placeholder hint, got %q", got)
	}
}
