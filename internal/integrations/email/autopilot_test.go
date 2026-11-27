package email

import (
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/integrations"
)

// TestAutopilotNotifyEmail: an autopilot event is in the default list, and the
// mail names the event, the run report in a line and the inbox count.
func TestAutopilotNotifyEmail(t *testing.T) {
	n := &Notifier{Cfg: config.EmailConfig{}}
	ev := integrations.Event{
		Kind: integrations.KindAutopilotReady, InitiativeID: "i1", InitiativeTitle: "CSV export",
		Reason: "merged idea/csv into main", Summary: "4 of 4 requirements verified; 4 commit(s)", InboxCount: 1,
	}
	if !n.Wants(ev) {
		t.Fatal("email does not want autopilot.ready_for_review by default")
	}
	if got := headline(ev); !strings.Contains(got, "Autopilot finished") || !strings.Contains(got, "CSV export") {
		t.Errorf("headline = %q", got)
	}
	b := body(ev, "")
	for _, want := range []string{"merged idea/csv into main", "Run report: 4 of 4 requirements verified", "1 item(s)", "idea inbox"} {
		if !strings.Contains(b, want) {
			t.Errorf("body lacks %q:\n%s", want, b)
		}
	}
}
