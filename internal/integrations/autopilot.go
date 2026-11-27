package integrations

import (
	"fmt"
	"strings"
)

// Autopilot notification text and the one rule that is about autopilot rather
// than about a channel: with autopilot on, the per-change-set "ready for
// review" ping is off, because an autopilot run approves change sets itself.

// AutopilotHeadline is the one-line subject of an autopilot notification.
func AutopilotHeadline(k Kind) string {
	switch k {
	case KindAutopilotReady:
		return "Autopilot finished"
	case KindAutopilotEscalated:
		return "Autopilot needs you"
	case KindAutopilotPaused:
		return "Autopilot paused"
	case KindAutopilotCapHit:
		return "Autopilot hit a cap"
	case KindAutopilotNoProgress:
		return "Autopilot has made no progress"
	}
	return string(k)
}

// AutopilotDetail is the body of an autopilot notification: the cause, the
// run report in one line, and how many items wait in the inbox.
func AutopilotDetail(ev Event) string {
	var parts []string
	if ev.Reason != "" {
		parts = append(parts, ev.Reason)
	}
	if ev.Summary != "" {
		parts = append(parts, ev.Summary)
	}
	if ev.InboxCount > 0 {
		parts = append(parts, fmt.Sprintf("%d item(s) in the inbox (idea inbox)", ev.InboxCount))
	} else if ev.Kind == KindAutopilotReady {
		parts = append(parts, "nothing waits for you")
	}
	return strings.Join(parts, " · ")
}

// quiet wraps a notification subscriber so it never wants the per-change-set
// ready_for_review event while autopilot is on.
type quiet struct {
	Subscriber
	autopilotOn func() bool
}

// Wants implements Subscriber.
func (q quiet) Wants(ev Event) bool {
	if ev.Kind == KindChangeSetReady && q.autopilotOn != nil && q.autopilotOn() {
		return false
	}
	return q.Subscriber.Wants(ev)
}

// QuietUnderAutopilot turns off sub's change_set.ready_for_review pings while
// autopilotOn reports true. It is for the notification channels (push, Slack,
// email); the Linear syncer needs the event to move an issue and is not wrapped.
// autopilotOn is read at ingest time, so a config reload takes effect at once.
func QuietUnderAutopilot(sub Subscriber, autopilotOn func() bool) Subscriber {
	return quiet{Subscriber: sub, autopilotOn: autopilotOn}
}
