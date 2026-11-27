package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// The autopilot flag edits the file instead of rewriting it: the block and the
// default dollar cap are added, everything else (comments, order, values) is
// where it was, and no temp file is left behind.
func TestNewAutopilotWritesOnlyTheAutopilotBlock(t *testing.T) {
	dir := gitRepoWithCommit(t)
	cfgDir := filepath.Join(dir, config.Dir)
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	original := "# why we run offline\nnetwork: disabled   # keep it that way\n\nbudget:\n  # a person set this\n  default_initiative_usd: 0\nreview:\n  max_cycles: 2\n"
	path := filepath.Join(cfgDir, "harness.yaml")
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if wrote, err := enableAutopilotForProject(dir, &out); err != nil || !wrote {
		t.Fatalf("enable = %v, %v", wrote, err)
	}
	got, _ := os.ReadFile(path)
	text := string(got)
	for _, keep := range []string{"# why we run offline", "network: disabled", "# keep it that way", "# a person set this", "max_cycles: 2"} {
		if !strings.Contains(text, keep) {
			t.Errorf("the edit dropped %q:\n%s", keep, text)
		}
	}
	for _, added := range []string{"autopilot:", "enabled: true", "max_rounds_per_task: 3", "max_release_minutes: 60", "default_initiative_usd: 20"} {
		if !strings.Contains(text, added) {
			t.Errorf("the edit did not add %q:\n%s", added, text)
		}
	}
	// Defaults of other sections were not written out.
	for _, unwanted := range []string{"executor:", "providers:", "git:", "check:", "default_model"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("the edit wrote an unrelated default %q:\n%s", unwanted, text)
		}
	}
	entries, _ := os.ReadDir(cfgDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".harness-") {
			t.Errorf("a temp file was left behind: %s", e.Name())
		}
	}
	cfg, err := config.Load(cfgDir)
	if err != nil || !cfg.Harness.Autopilot.Enabled || cfg.Harness.Budget.DefaultInitiativeUSD != 20 {
		t.Fatalf("loaded = %+v, %v", cfg.Harness.Autopilot, err)
	}
}

// A value a person chose survives: auto_merge false, a dollar cap, and caps.
func TestNewAutopilotKeepsChosenValues(t *testing.T) {
	dir := gitRepoWithCommit(t)
	cfgDir := filepath.Join(dir, config.Dir)
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	original := "autopilot:\n  enabled: false\n  auto_merge: false\n  max_rounds_per_task: 5\nbudget:\n  default_initiative_usd: 7\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "harness.yaml"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if _, err := enableAutopilotForProject(dir, &out); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Harness.Autopilot
	if !a.Enabled || a.AutoMergeEnabled() || a.MaxRoundsPerTask != 5 || cfg.Harness.Budget.DefaultInitiativeUSD != 7 {
		t.Fatalf("autopilot %+v, usd %v: a chosen value was overwritten", a, cfg.Harness.Budget.DefaultInitiativeUSD)
	}
}

// `idea resolve` takes the full id, or the short one when it is unambiguous.
func TestResolveAcceptsTheFullAndTheShortInboxID(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/inbox", apInbox())
	posts := f.recordPosts("/api/v1/projects/p1/decisions/d1/resolve")
	if _, _, err := run(t, "resolve", "ini-1:decision:DEC-1", "1"); err != nil {
		t.Fatalf("full id: %v", err)
	}
	if _, _, err := run(t, "resolve", "decision:DEC-1", "1"); err != nil {
		t.Fatalf("short id: %v", err)
	}
	if len(*posts) != 2 {
		t.Fatalf("posts = %v", *posts)
	}
	// The listing shows the short form, which is what to type.
	out, _, _ := run(t, "inbox")
	if !strings.Contains(out, "decision:DEC-1") || strings.Contains(out, "ini-1:decision:DEC-1") {
		t.Fatalf("inbox shows %s", out)
	}
}
