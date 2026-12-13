package integrations

import (
	"fmt"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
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
// ready_for_review event for an initiative that autopilot runs.
type quiet struct {
	Subscriber
	drivenFor func(initiativeID string) bool
}

// Wants implements Subscriber.
func (q quiet) Wants(ev Event) bool {
	if ev.Kind == KindChangeSetReady && q.drivenFor != nil && ev.InitiativeID != "" && q.drivenFor(ev.InitiativeID) {
		return false
	}
	return q.Subscriber.Wants(ev)
}

// QuietUnderAutopilot turns off sub's change_set.ready_for_review pings for an
// initiative that autopilot runs (drivenFor reports it). It is for the
// notification channels (push, Slack, email); the Linear syncer needs the event
// to move an issue and is not wrapped. drivenFor is asked at ingest time, per
// initiative: one built by hand in the same project still pings.
func QuietUnderAutopilot(sub Subscriber, drivenFor func(initiativeID string) bool) Subscriber {
	return quiet{Subscriber: sub, drivenFor: drivenFor}
}

// JudgmentReasonText explains a JudgmentReason in one line.
func JudgmentReasonText(reason string) string {
	switch domain.JudgmentReason(reason) {
	case domain.JudgmentPRDReview:
		return "the PRD review did not converge"
	case domain.JudgmentPlanReview:
		return "the execution-plan review raised blocking findings"
	case domain.JudgmentPlanDependencies:
		return "the execution plan has unresolved task dependencies"
	case domain.JudgmentPRDGate:
		return "the PRD passed its review and waits for approval (autopilot.prd_gate)"
	case domain.JudgmentPlanGate:
		return "the plan passed its review and waits for approval (autopilot.plan_gate)"
	case domain.JudgmentVerification:
		return "a requirement failed verification after completion"
	case domain.JudgmentBudget:
		return "it reached its spending cap"
	case "":
		return "a human decision is needed"
	}
	return reason
}
