package config

import (
	"reflect"
	"strings"
	"testing"
)

// TestExperimentalConfig is AC-16 on the config side: every flag defaults to
// off, a flag turns its feature on, unknown names are refused, and a feature
// the project already uses counts as enabled.
func TestExperimentalConfig(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		cfg, err := loadHarnessYAML(t, "network: disabled\n")
		if err != nil {
			t.Fatal(err)
		}
		st := NewExperimentalState(cfg.Harness.Experimental, cfg.Harness.InUse())
		for _, n := range ExperimentalNames() {
			if st.Enabled(n) {
				t.Errorf("%s must be off on a project that does not use it", n)
			}
		}
		if st.Suggestion() != "" {
			t.Errorf("nothing in use, nothing to suggest: %q", st.Suggestion())
		}
	})

	t.Run("every name round-trips through the schema", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("experimental:\n")
		for _, n := range ExperimentalNames() {
			b.WriteString("  " + n + ": true\n")
		}
		cfg, err := loadHarnessYAML(t, b.String())
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range ExperimentalNames() {
			if !cfg.Harness.Experimental.Flag(n) {
				t.Errorf("%s: set in yaml but Flag reports false", n)
			}
		}
	})

	t.Run("unknown flag is rejected", func(t *testing.T) {
		if _, err := loadHarnessYAML(t, "experimental:\n  telepathy: true\n"); err == nil {
			t.Fatal("an unknown experimental flag must fail validation")
		}
	})

	t.Run("web push and slack stay out", func(t *testing.T) {
		for _, n := range ExperimentalNames() {
			if strings.Contains(n, "push") || strings.Contains(n, "slack") {
				t.Errorf("%s: web push and Slack notify-only are never experimental (H1)", n)
			}
		}
	})

	t.Run("in-use detection", func(t *testing.T) {
		cfg, err := loadHarnessYAML(t, "integrations:\n  telegram: {}\nautomations:\n  eval:\n    enabled: false\n    model: demo/demo\n")
		if err != nil {
			t.Fatal(err)
		}
		st := NewExperimentalState(cfg.Harness.Experimental, cfg.Harness.InUse())
		if !st.Enabled(ExpChannels) || !st.Enabled(ExpAutomations) {
			t.Fatalf("a configured Telegram channel and an eval automation count as enabled: %+v", st)
		}
		if st.Enabled(ExpOutcomes) || st.Enabled(ExpOpenHands) {
			t.Fatalf("features that are not in use stay off: %+v", st)
		}
		if !reflect.DeepEqual(st.InUse, []string{ExpAutomations, ExpChannels}) {
			t.Fatalf("InUse = %v", st.InUse)
		}
		if s := st.Suggestion(); !strings.Contains(s, "experimental.automations: true") {
			t.Fatalf("the suggestion must name the flag: %q", s)
		}
	})

	t.Run("a set flag is not suggested again", func(t *testing.T) {
		cfg, err := loadHarnessYAML(t, "experimental:\n  channels: true\nintegrations:\n  telegram: {}\n")
		if err != nil {
			t.Fatal(err)
		}
		st := NewExperimentalState(cfg.Harness.Experimental, cfg.Harness.InUse())
		if !st.Enabled(ExpChannels) || len(st.InUse) != 0 || st.Suggestion() != "" {
			t.Fatalf("a flagged feature needs no suggestion: %+v", st)
		}
	})
}
