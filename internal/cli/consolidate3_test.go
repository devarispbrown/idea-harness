package cli

import (
	"strings"
	"testing"
)

// With a daemon running, `idea help` asks it: the daemon knows state the config
// does not (here, a capture token), and its answer wins over the config.
func TestExperimentalHelpAsksTheDaemon(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	f := newFakeDaemon(t)
	f.json("GET /api/v1/projects/{projectId}/experimental", map[string]any{
		"flags":   map[string]bool{"outcomes": true},
		"in_use":  []string{"capture"},
		"enabled": map[string]bool{"outcomes": true, "capture": true},
	})
	_, stderr, err := run(t, "help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "capture token") || !strings.Contains(stderr, "objectives") {
		t.Errorf("the daemon's answer should list capture (in use) and outcomes (set):\n%s", stderr)
	}
	if !strings.Contains(stderr, "experimental.capture: true") {
		t.Errorf("in-use capture should suggest its flag:\n%s", stderr)
	}
	if !f.asked("/experimental") {
		t.Errorf("help never asked the daemon: %v", f.requests)
	}
}

// With no daemon, help falls back to the config and starts nothing.
func TestExperimentalHelpWithoutADaemonUsesConfig(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("IDEA_HARNESS_ADDR", "127.0.0.1:1")
	t.Setenv("IDEA_HARNESS_STATE", t.TempDir())
	_, stderr, err := run(t, "help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "capture token") {
		t.Errorf("nothing is on without a daemon or a flag:\n%s", stderr)
	}
}
