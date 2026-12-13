package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

func channelProject(t *testing.T, harness string) string {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, config.Dir)
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "harness.yaml"), []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return cfgDir
}

// `idea channel slack --channel '#general'` was written to harness.yaml and
// then failed at the first notification; a name is refused up front.
func TestChannelSlackRefusesAChannelName(t *testing.T) {
	cfgDir := channelProject(t, "network: disabled\n")
	_, _, err := run(t, "channel", "slack", "--channel", "#general")
	if err == nil || !strings.Contains(err.Error(), "channel ID") {
		t.Fatalf("err = %v, want a refusal naming a channel ID", err)
	}
	if data, _ := os.ReadFile(filepath.Join(cfgDir, "harness.yaml")); strings.Contains(string(data), "general") {
		t.Fatalf("the refused channel was written:\n%s", data)
	}
}

// Re-running with a new channel and no --allowed-users must keep the list.
func TestChannelSlackRerunKeepsAllowedUsers(t *testing.T) {
	cfgDir := channelProject(t, "integrations:\n  slack:\n    channel: C0AAAAAA1\n    allowed_users: [U0AAAA1]\n    bot_token_env: MY_BOT\n")
	if _, _, err := run(t, "channel", "slack", "--channel", "C0BBBBBB2"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Harness.Integrations.Slack
	if s == nil || s.Channel != "C0BBBBBB2" || len(s.AllowedUsers) != 1 || s.AllowedUsers[0] != "U0AAAA1" || s.BotTokenEnv != "MY_BOT" {
		t.Fatalf("slack config after re-run = %+v", s)
	}
}

func TestChannelEmailRefusesABadAddress(t *testing.T) {
	channelProject(t, "network: disabled\n")
	_, _, err := run(t, "channel", "email", "--to", "not-an-email", "--from", "idea@example.com", "--smtp-host", "smtp.example.com")
	if err == nil || !strings.Contains(err.Error(), "email address") {
		t.Fatalf("err = %v, want a refusal naming the address", err)
	}
}

// A config written with a "#name" before the check still loads, and the same
// command repairs it.
func TestChannelSlackRepairsAnOldChannelName(t *testing.T) {
	cfgDir := channelProject(t, "integrations:\n  slack:\n    channel: \"#general\"\n    allowed_users: [U0AAAA1]\n")
	if _, _, err := run(t, "channel", "slack", "--channel", "C0123456789"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgDir)
	if err != nil || cfg.Harness.Integrations.Slack.Channel != "C0123456789" || len(cfg.Harness.Integrations.Slack.AllowedUsers) != 1 {
		t.Fatalf("after repair: %+v, %v", cfg.Harness.Integrations.Slack, err)
	}
}
