package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// TestInitConfigWritesGitignore pins the review defect D fix: `idea init`
// writes .idea-harness/.gitignore drawing the line between committable
// config (project.yaml, harness.yaml, roles/) and the harness's own local
// scratch state (tmp/, used by fsdiff's atomic write) -- without it, a fresh
// .idea-harness/ tree is entirely untracked and a plain `git add -A` sweeps
// scratch files into a user's own commit right along with real config.
func TestInitConfigWritesGitignore(t *testing.T) {
	root := t.TempDir()
	if err := InitConfig(root); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".idea-harness", ".gitignore"))
	if err != nil {
		t.Fatalf("read .idea-harness/.gitignore: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "/tmp/") {
		t.Errorf(".gitignore = %q, want it to ignore tmp/ (the harness's own scratch space)", content)
	}
	// It must NOT ignore the files that are meant to be committed -- checked
	// against the actual pattern lines only, not the explanatory comments
	// (which legitimately name harness.yaml/project.yaml/roles/ in prose).
	var patternLines []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patternLines = append(patternLines, line)
	}
	for _, committable := range []string{"harness.yaml", "project.yaml", "roles"} {
		for _, line := range patternLines {
			if strings.Contains(line, committable) {
				t.Errorf("pattern line %q ignores %s, which is meant to be committed", line, committable)
			}
		}
	}
}

// TestInitConfigCreatesCommittableConfig is a baseline sanity check that
// InitConfig still produces exactly the files/dirs the fix's own reasoning
// depends on: harness.yaml, project.yaml, and roles/ actually exist.
func TestInitConfigCreatesCommittableConfig(t *testing.T) {
	root := t.TempDir()
	if err := InitConfig(root); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(root, ".idea-harness", "harness.yaml"),
		filepath.Join(root, ".idea-harness", "project.yaml"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected %s to exist: %v", p, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, ".idea-harness", "roles"))
	if err != nil || len(entries) == 0 {
		t.Errorf("expected .idea-harness/roles/ to be populated, err=%v entries=%d", err, len(entries))
	}
}

// TestInitConfigEnablesAutopilot pins milestone 10 section 2 (R4/R8): a new
// project's harness.yaml has autopilot on with every cap spelled out and a $20
// measured spend cap, and the file loads under the same validation as any
// other. Autopilot needs a git worktree, so outside a git repository the block
// (or with no commit yet) is left out (enabled there would refuse every
// execute) and only the spend cap is written.
func TestInitConfigEnablesAutopilot(t *testing.T) {
	load := func(t *testing.T, root string) config.HarnessConfig {
		t.Helper()
		if err := InitConfig(root); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(filepath.Join(root, ".idea-harness"))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Harness
	}
	t.Run("git repository with a commit", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not available")
		}
		root := t.TempDir()
		for _, args := range [][]string{
			{"init", "-q"},
			{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "first"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
		}
		h := load(t, root)
		a := h.Autopilot
		if !a.Enabled || a.PRDGate || a.PlanGate || a.ReleaseGate || !a.AutoMergeEnabled() {
			t.Fatalf("autopilot = %+v, want enabled with every gate off and auto_merge on", a)
		}
		if a.MaxRoundsPerTask != 3 || a.MaxReleaseMinutes != 60 || a.MaxParallelTasks != 1 {
			t.Fatalf("caps = %+v, want the documented defaults written out", a)
		}
		if h.Budget.DefaultInitiativeUSD != 20 {
			t.Fatalf("budget.default_initiative_usd = %v, want 20", h.Budget.DefaultInitiativeUSD)
		}
	})
	t.Run("a repository with no commit yet", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not available")
		}
		root := t.TempDir()
		cmd := exec.Command("git", "init", "-q")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, out)
		}
		if h := load(t, root); h.Autopilot.Enabled {
			t.Fatalf("autopilot must stay off until there is a commit to branch from: %+v", h.Autopilot)
		}
	})
	t.Run("not a git repository", func(t *testing.T) {
		h := load(t, t.TempDir())
		if h.Autopilot.Enabled {
			t.Fatalf("autopilot must stay off outside a git repository: %+v", h.Autopilot)
		}
		if h.Budget.DefaultInitiativeUSD != 20 {
			t.Fatalf("budget.default_initiative_usd = %v, want 20", h.Budget.DefaultInitiativeUSD)
		}
	})
}

// A symlink at a config path is kept, not written through.
func TestInitConfigDoesNotWriteThroughASymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".idea-harness")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "outside.yaml")
	if err := os.Symlink(target, filepath.Join(dir, "harness.yaml")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := InitConfig(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("init wrote through the symlink to %s", target)
	}
}

// A cloned repository can carry .idea-harness/ with symlinks in it: init
// writes through none of them.
func TestInitConfigRefusesSymlinksInTheConfigTree(t *testing.T) {
	outside := t.TempDir()
	victim := filepath.Join(outside, "bashrc")
	if err := os.WriteFile(victim, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .gitignore symlinked to a file outside: replaced, not written through.
	root := t.TempDir()
	dir := filepath.Join(root, ".idea-harness")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, ".gitignore")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := InitConfig(root); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep me\n" {
		t.Fatalf("init wrote through the .gitignore symlink: %q", b)
	}
	if fi, _ := os.Lstat(filepath.Join(dir, ".gitignore")); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal(".gitignore is still a symlink")
	}
	// A symlinked .idea-harness/ or roles/ is refused.
	for _, link := range []string{".idea-harness", ".idea-harness/roles"} {
		root := t.TempDir()
		if link != ".idea-harness" {
			if err := os.MkdirAll(filepath.Join(root, ".idea-harness"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(outside, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
		if err := InitConfig(root); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("%s symlinked: err = %v", link, err)
		}
	}
}

// An empty harness.yaml (a crash between create and write) is replaced, so
// the project does not load defaults from it forever.
func TestInitConfigRepairsAnEmptyFile(t *testing.T) {
	root := t.TempDir()
	if err := InitConfig(root); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, ".idea-harness", "harness.yaml")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	existed, err := InitConfigReport(root)
	if err != nil {
		t.Fatal(err)
	}
	if existed {
		t.Fatal("an empty harness.yaml counted as existing config")
	}
	if fi, _ := os.Stat(p); fi.Size() == 0 {
		t.Fatal("the empty harness.yaml was kept")
	}
}
