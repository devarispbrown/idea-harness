package slack

import (
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/integrations"
)

// TestAutopilotNotifySlack: the five autopilot events are in Slack's default
// list and each renders a headline with the cause, the report summary and the
// inbox count.
func TestAutopilotNotifySlack(t *testing.T) {
	n := &Notifier{Cfg: config.SlackConfig{Channel: "C1"}}
	for _, k := range integrations.AutopilotKinds {
		ev := integrations.Event{
			Kind: k, InitiativeTitle: "CSV export", Reason: "the release used its 12 rounds",
			Summary: "3 of 4 requirements verified", InboxCount: 2,
		}
		if !n.Wants(ev) {
			t.Errorf("%s: not in Slack's default events", k)
		}
		h := headline(ev)
		for _, want := range []string{"CSV export", "the release used its 12 rounds", "3 of 4 requirements verified", "2 item(s) in the inbox"} {
			if !strings.Contains(h, want) {
				t.Errorf("%s: headline %q lacks %q", k, h, want)
			}
		}
		if blocks := buildBlocks(ev, "", "", JudgmentItems{}); len(blocks) == 0 {
			t.Errorf("%s: no blocks", k)
		}
	}
}
