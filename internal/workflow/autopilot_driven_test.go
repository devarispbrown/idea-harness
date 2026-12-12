package workflow

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestAutopilotDriven: `driven` is about the initiative, not the project. An
// initiative autopilot has not touched is not driven even with autopilot on;
// one with a journal or a release branch is.
func TestAutopilotDriven(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)

	st, err := f.eng.AutopilotStatus(ctx, f.iniID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Driven {
		t.Fatalf("a fresh initiative: enabled %v, driven %v; want enabled and not driven", st.Enabled, st.Driven)
	}

	// Built by hand: a change set awaiting review is an inbox item, and the
	// initiative is still not driven.
	task := f.tasks["A"]
	cs := &domain.ChangeSet{InitiativeID: f.iniID, TaskID: task.ID, PatchDigest: "x"}
	if err := f.db.CreateChangeSet(ctx, cs); err != nil {
		t.Fatal(err)
	}
	for _, to := range []domain.ChangeSetStatus{domain.ChangeSetChecksRunning, domain.ChangeSetReviewRequired} {
		prev := domain.ChangeSetDraft
		if to == domain.ChangeSetReviewRequired {
			prev = domain.ChangeSetChecksRunning
		}
		if err := f.db.TransitionChangeSet(ctx, cs.ID, prev, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	items, err := f.eng.Inbox(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	var review *InboxItem
	for i := range items {
		if items[i].Kind == "change_set" {
			review = &items[i]
		}
	}
	if review == nil || review.ID != f.iniID+":review:"+cs.HumanID || len(review.Actions) != 2 ||
		review.Actions[0].Path != "/change-sets/"+cs.ID+"/review" || review.Actions[0].Body["verdict"] != "approved" || review.Actions[1].Body["verdict"] != "rejected" {
		t.Fatalf("review item = %+v", review)
	}
	// The action's body is what a client sends verbatim: the engine must take
	// it (it used to say "approve", which the review API refuses with a 400).
	if err := f.eng.ReviewChangeSet(ctx, f.iniID, cs.ID, review.Actions[1].Body["verdict"].(string)); err != nil {
		t.Fatalf("following the inbox's Reject action: %v", err)
	}
	if st, _ := f.eng.AutopilotStatus(ctx, f.iniID, false); st.Driven {
		t.Fatal("an initiative with a hand-made change set is driven")
	}

	// Any autopilot journal event makes it driven.
	f.eng.apAppend(ctx, f.iniID, apEvStarted, apRecord{})
	if st, _ := f.eng.AutopilotStatus(ctx, f.iniID, false); !st.Driven {
		t.Fatal("an initiative with a journal is not driven")
	}

	// And so does a release branch, with no journal.
	g := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if _, err := g.eng.EnsureAutopilotWorkspace(ctx, g.iniID); err != nil {
		t.Fatal(err)
	}
	if st, _ := g.eng.AutopilotStatus(ctx, g.iniID, false); !st.Driven || st.Branch == "" {
		t.Fatalf("an initiative with a release branch: driven %v, branch %q", st.Driven, st.Branch)
	}
}
