package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadHarnessYAML(t *testing.T, yml string) (Config, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "harness.yaml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(dir)
}

// TestAutopilotCaps is AC-19: autopilot never runs without finite, positive
// round and minute caps, and its defaults are the documented ones.
func TestAutopilotCaps(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		cfg, err := loadHarnessYAML(t, "network: disabled\n")
		if err != nil {
			t.Fatal(err)
		}
		a := cfg.Harness.Autopilot
		if a.Enabled || a.PRDGate || a.PlanGate || a.ReleaseGate {
			t.Fatalf("autopilot and every gate must default to off: %+v", a)
		}
		if !a.AutoMergeEnabled() {
			t.Fatal("auto_merge must default to true")
		}
		if a.RoundsPerTask() != 3 || a.ReleaseMinutes() != 60 || a.ParallelTasks() != 1 {
			t.Fatalf("defaults wrong: %d %d %d", a.RoundsPerTask(), a.ReleaseMinutes(), a.ParallelTasks())
		}
	})
	t.Run("enabled with omitted caps uses finite defaults", func(t *testing.T) {
		cfg, err := loadHarnessYAML(t, "autopilot:\n  enabled: true\n")
		if err != nil {
			t.Fatal(err)
		}
		a := cfg.Harness.Autopilot
		if a.RoundsPerTask() <= 0 || a.ReleaseMinutes() <= 0 {
			t.Fatalf("caps must be finite and positive: %+v", a)
		}
	})
	t.Run("release rounds are 3 x tasks, capped at 30", func(t *testing.T) {
		var a AutopilotConfig
		for tasks, want := range map[int]int{0: 3, 1: 3, 4: 12, 10: 30, 50: 30} {
			if got := a.RoundsPerRelease(tasks); got != want {
				t.Errorf("RoundsPerRelease(%d) = %d, want %d", tasks, got, want)
			}
		}
		a.MaxRoundsPerRelease = 7
		if a.RoundsPerRelease(50) != 7 {
			t.Error("an explicit max_rounds_per_release must win")
		}
	})
	for name, yml := range map[string]string{
		"negative rounds per task":    "autopilot:\n  enabled: true\n  max_rounds_per_task: -1\n",
		"negative minutes":            "autopilot:\n  enabled: true\n  max_release_minutes: -5\n",
		"negative rounds per release": "autopilot:\n  enabled: true\n  max_rounds_per_release: -1\n",
		"unknown key":                 "autopilot:\n  enabled: true\n  max_dollars: 3\n",
		"non-integer minutes":         "autopilot:\n  enabled: true\n  max_release_minutes: forever\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadHarnessYAML(t, yml); err == nil {
				t.Fatal("Load accepted an autopilot config without finite positive caps")
			}
		})
	}
	t.Run("write refuses what load refuses", func(t *testing.T) {
		h := Default().Harness
		h.Autopilot = AutopilotConfig{Enabled: true, MaxReleaseMinutes: -1}
		if err := WriteHarness(t.TempDir(), h); err == nil || !strings.Contains(err.Error(), "max_release_minutes") {
			t.Fatalf("WriteHarness error = %v", err)
		}
	})
	t.Run("an untouched block is not written", func(t *testing.T) {
		data, err := MarshalHarness(Default().Harness)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "autopilot") {
			t.Fatalf("existing projects must gain no autopilot key on save:\n%s", data)
		}
	})
	t.Run("round trip keeps an explicit auto_merge false", func(t *testing.T) {
		dir := t.TempDir()
		f := false
		h := Default().Harness
		h.Autopilot = AutopilotConfig{Enabled: true, AutoMerge: &f, MaxRoundsPerTask: 2}
		if err := WriteHarness(dir, h); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Harness.Autopilot.AutoMergeEnabled() || cfg.Harness.Autopilot.RoundsPerTask() != 2 {
			t.Fatalf("round trip lost values: %+v", cfg.Harness.Autopilot)
		}
	})
}
