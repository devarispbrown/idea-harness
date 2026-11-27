package integrations

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// TestAutopilotNotify is AC-18 on the bus: each of the five autopilot events
// the engine journals reaches every subscriber once, as its own kind, carrying
// the cause, the report summary and the inbox count; the five are in the
// default Slack/email list and in the vocabulary; and with autopilot on the
// per-change-set ready_for_review ping is dropped from a notification channel
// but not from one that is not wrapped (Linear moves an issue on it).
func TestAutopilotNotify(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "state.db"))

	slackLike := &recorder{name: "slack"}
	pushLike := &recorder{name: "push"}
	emailLike := &recorder{name: "email"}
	linearLike := &recorder{name: "linear"}
	driven := map[string]bool{}
	d := NewDispatcher(db, "p1", []Subscriber{
		QuietUnderAutopilot(slackLike, func(id string) bool { return driven[id] }),
		QuietUnderAutopilot(pushLike, func(id string) bool { return driven[id] }),
		QuietUnderAutopilot(emailLike, func(id string) bool { return driven[id] }),
		linearLike,
	}, nil, Options{})
	if err := d.Init(ctx); err != nil {
		t.Fatal(err)
	}
	ini := newInitiative(t, db, "CSV export")
	driven[ini.ID] = true
	hand := newInitiative(t, db, "Built by hand")

	journal := func(eventType string, rec map[string]any) {
		t.Helper()
		b, _ := json.Marshal(rec)
		if err := db.ApplyNoop(ctx, store.Event{AggregateType: "initiative", AggregateID: ini.ID,
			Actor: store.ActorAutopilot, EventType: eventType, Operation: string(b)}); err != nil {
			t.Fatal(err)
		}
	}
	summary := "3 of 4 requirements verified; 1 need you; 4 commit(s); $1.20 measured"
	journal("autopilot.escalated", map[string]any{"task": "TASK-2", "reason": "hard_stop", "why": "TASK-2: secret_sweep on CHG-2", "summary": summary, "inbox": 2})
	journal("autopilot.cap_hit", map[string]any{"reason": "cap_hit", "why": "the release used its 12 rounds", "summary": summary, "inbox": 1})
	journal("autopilot.paused", map[string]any{"why": "the daemon restarted; the run continues", "summary": summary})
	journal("autopilot.no_progress", map[string]any{"why": "nothing has changed for 16 minutes while the run is working", "summary": summary})
	journal("autopilot.ready_for_review", map[string]any{"outcome": "complete", "why": "merged idea/csv into main", "summary": summary, "inbox": 1})
	// The bookkeeping events the journal also holds are not notifications.
	journal("autopilot.round", map[string]any{"task": "TASK-1", "round": 1})
	journal("autopilot.merged", map[string]any{"merge_sha": "abc123"})

	d.Tick(ctx)

	want := []Kind{KindAutopilotEscalated, KindAutopilotCapHit, KindAutopilotPaused, KindAutopilotNoProgress, KindAutopilotReady}
	for _, sub := range []*recorder{slackLike, pushLike, emailLike, linearLike} {
		got := sub.kindsGot()
		// The initiative's own creation precedes the journal; ignore it.
		var autopilot []Kind
		for _, k := range got {
			if k.IsAutopilot() {
				autopilot = append(autopilot, k)
			}
		}
		if len(autopilot) != len(want) {
			t.Fatalf("%s got %v, want exactly one of each of %v", sub.name, autopilot, want)
		}
		for i := range want {
			if autopilot[i] != want[i] {
				t.Fatalf("%s event %d = %s, want %s", sub.name, i, autopilot[i], want[i])
			}
		}
	}
	for _, ev := range slackLike.got {
		if !ev.Kind.IsAutopilot() {
			continue
		}
		if ev.Summary != summary {
			t.Errorf("%s: summary = %q", ev.Kind, ev.Summary)
		}
		if ev.InitiativeID != ini.ID || ev.InitiativeTitle != "CSV export" {
			t.Errorf("%s: initiative = %q %q", ev.Kind, ev.InitiativeID, ev.InitiativeTitle)
		}
		if ev.Reason == "" {
			t.Errorf("%s: no reason", ev.Kind)
		}
		detail := AutopilotDetail(ev)
		if !strings.Contains(detail, summary) {
			t.Errorf("%s: detail %q lacks the summary", ev.Kind, detail)
		}
		if ev.Kind == KindAutopilotEscalated && (ev.InboxCount != 2 || !strings.Contains(detail, "2 item(s) in the inbox")) {
			t.Errorf("escalated: inbox %d, detail %q", ev.InboxCount, detail)
		}
		if ev.Kind == KindAutopilotEscalated && ev.TaskCode != "TASK-2" {
			t.Errorf("escalated: task = %q", ev.TaskCode)
		}
	}

	// ready_for_review for a change set: dropped for the notification channels
	// while autopilot is on, still delivered to a subscriber that is not wrapped.
	cs := newReadyChangeSet(t, db, ini.ID)
	d.Tick(ctx)
	if has(slackLike.kindsGot(), KindChangeSetReady) || has(pushLike.kindsGot(), KindChangeSetReady) || has(emailLike.kindsGot(), KindChangeSetReady) {
		t.Fatalf("a change set ping was sent with autopilot on (%s)", cs)
	}
	if !has(linearLike.kindsGot(), KindChangeSetReady) {
		t.Fatal("the unwrapped subscriber lost change_set.ready_for_review")
	}
	// An initiative built by hand in the same project is not muted: the mute is
	// per initiative, not the project's setting.
	newReadyChangeSet(t, db, hand.ID)
	d.Tick(ctx)
	if !has(slackLike.kindsGot(), KindChangeSetReady) || !has(pushLike.kindsGot(), KindChangeSetReady) {
		t.Fatal("a hand-built initiative's change set was muted because another initiative is driven")
	}
	// A driven initiative is still muted afterwards.
	before := countKind(slackLike.kindsGot(), KindChangeSetReady)
	newReadyChangeSet(t, db, ini.ID)
	d.Tick(ctx)
	if countKind(slackLike.kindsGot(), KindChangeSetReady) != before {
		t.Fatal("a driven initiative's change set pinged")
	}
	// Not driven any more: the ping is back.
	delete(driven, ini.ID)
	newReadyChangeSet(t, db, ini.ID)
	d.Tick(ctx)
	if !has(slackLike.kindsGot(), KindChangeSetReady) {
		t.Fatal("change_set.ready_for_review is not sent with autopilot off")
	}
}

// newReadyChangeSet creates a task and a change set for it and moves the change
// set to review_required, which is what the bus calls change_set.ready_for_review.
func newReadyChangeSet(t *testing.T, db *store.DB, initiativeID string) string {
	t.Helper()
	ctx := context.Background()
	task := &domain.Task{InitiativeID: initiativeID, Title: "Toggle", Statement: "s", Status: domain.TaskReady, Priority: domain.RequirementPriority("must")}
	cs := &domain.ChangeSet{InitiativeID: initiativeID, PatchDigest: "x"}
	for _, err := range []error{
		db.CreateTask(ctx, task, "", nil),
		func() error { cs.TaskID = task.ID; return db.CreateChangeSet(ctx, cs) }(),
		db.TransitionChangeSet(ctx, cs.ID, domain.ChangeSetDraft, domain.ChangeSetChecksRunning, ""),
		db.TransitionChangeSet(ctx, cs.ID, domain.ChangeSetChecksRunning, domain.ChangeSetReviewRequired, ""),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return cs.HumanID
}

func countKind(kinds []Kind, k Kind) int {
	n := 0
	for _, x := range kinds {
		if x == k {
			n++
		}
	}
	return n
}

func has(kinds []Kind, k Kind) bool {
	for _, x := range kinds {
		if x == k {
			return true
		}
	}
	return false
}

// TestAutopilotNotifyDefaults: the five kinds are in the vocabulary and in the
// default list Slack and email read.
func TestAutopilotNotifyDefaults(t *testing.T) {
	in := func(list []string, k Kind) bool {
		for _, s := range list {
			if s == string(k) {
				return true
			}
		}
		return false
	}
	for _, k := range AutopilotKinds {
		if !in(config.IntegrationEventKinds, k) {
			t.Errorf("%s is not in config.IntegrationEventKinds", k)
		}
		if !in(config.DefaultSlackEvents, k) {
			t.Errorf("%s is not in config.DefaultSlackEvents", k)
		}
		if !k.IsAutopilot() {
			t.Errorf("IsAutopilot(%s) = false", k)
		}
		if AutopilotHeadline(k) == string(k) {
			t.Errorf("%s has no headline", k)
		}
	}
	if Kind("run.failed").IsAutopilot() {
		t.Error("run.failed is not an autopilot kind")
	}
}
