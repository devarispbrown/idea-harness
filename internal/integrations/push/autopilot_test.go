package push

import (
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/integrations"
)

// TestAutopilotNotifyPayload: the autopilot kinds are push kinds, and the
// payload says what happened, the report in a line and the inbox count.
func TestAutopilotNotifyPayload(t *testing.T) {
	for _, k := range integrations.AutopilotKinds {
		if !ValidKind(string(k)) {
			t.Errorf("%s is not a push kind", k)
		}
	}
	ev := integrations.Event{
		Kind: integrations.KindAutopilotEscalated, ProjectID: "p1", InitiativeID: "i1", InitiativeTitle: "CSV export",
		Reason: "TASK-2: secret_sweep on CHG-2", Summary: "3 of 4 requirements verified", InboxCount: 2,
	}
	p := BuildPayload(ev, func(s string) string { return strings.ReplaceAll(s, "CHG-2", "[x]") })
	if p.Title != "Autopilot needs you: CSV export" {
		t.Errorf("title = %q", p.Title)
	}
	for _, want := range []string{"secret_sweep on [x]", "3 of 4 requirements verified", "2 item(s) in the inbox"} {
		if !strings.Contains(p.Body, want) {
			t.Errorf("body %q lacks %q", p.Body, want)
		}
	}
	if p.Tag != "autopilot.escalated:i1" {
		t.Errorf("tag = %q", p.Tag)
	}
}
