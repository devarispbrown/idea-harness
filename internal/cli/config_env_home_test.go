package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// A project inside a dotfiles repo rooted at $HOME is "in a repository", but
// autopilot would branch and merge in the dotfiles. Warn, do not fail.
func TestAutopilotInsideAHomeDirRepoWarns(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "code", "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	cfg.Harness.Autopilot.Enabled = true
	got := projectEnvProblems(cfg, proj)
	if len(got) != 1 || got[0].Severity != config.SeverityWarn || !strings.Contains(got[0].Message, "home directory") {
		t.Fatalf("problems = %+v", got)
	}
}
