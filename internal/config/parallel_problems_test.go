package config

import "testing"

// max_parallel_tasks above 1 is accepted but only 1 is honoured: validate and
// doctor warn (config audit P3-14) instead of letting it look effective.
func TestProblemsWarnAboutMaxParallelTasks(t *testing.T) {
	clearProviderKeys(t)
	find := func(h HarnessConfig) *Problem {
		for _, p := range (Config{Harness: h}).Problems() {
			if p.Field == "harness.autopilot.max_parallel_tasks" {
				return &p
			}
		}
		return nil
	}
	if p := find(HarnessConfig{Autopilot: AutopilotConfig{MaxParallelTasks: 4}}); p == nil || p.Severity != SeverityWarn {
		t.Fatalf("max_parallel_tasks: 4 = %+v, want a warning", p)
	}
	for _, n := range []int{0, 1} {
		if p := find(HarnessConfig{Autopilot: AutopilotConfig{MaxParallelTasks: n}}); p != nil {
			t.Errorf("max_parallel_tasks: %d warned: %+v", n, p)
		}
	}
}
