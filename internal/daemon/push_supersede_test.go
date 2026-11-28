package daemon

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/integrations"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// A push row that waited out a backoff is not sent once the change set it
// announced has been decided: the row counts as delivered, not dead.
func TestPushDropsASupersededNotificationAfterBackoff(t *testing.T) {
	rt, ts, token, projectID := newPushServer(t)
	fake := newFakePushService(t)
	sub := fake.subscribe(t, ts, token, projectID, "/push/phone", "")
	pr, err := rt.EnsureProject(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	name := store.PushSubscriberName(sub.ID)
	waitFor(t, "cursor", func() bool {
		_, ok, _ := pr.db.IntegrationCursor(ctx, name)
		return ok
	})

	// The push service is down: the first attempt fails and the row backs off.
	fake.mu.Lock()
	fake.status["/push/phone"] = http.StatusServiceUnavailable
	fake.mu.Unlock()
	cs := reviewableChangeSet(t, pr.db)
	waitFor(t, "a failed first attempt", func() bool {
		st, _ := pr.db.IntegrationOutboxStats(ctx, name)
		return st.Pending == 1 && st.LastError != ""
	})

	// While the row waits, the change set is decided; the service recovers.
	if err := pr.db.TransitionChangeSet(ctx, cs.ID, domain.ChangeSetReviewRequired, domain.ChangeSetRejected, ""); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	delete(fake.status, "/push/phone")
	fake.mu.Unlock()

	deadline := time.Now().Add(10 * time.Second)
	for {
		st, _ := pr.db.IntegrationOutboxStats(ctx, name)
		if st.Dead != 0 {
			t.Fatalf("a superseded notification was dead-lettered: %+v", st)
		}
		if st.Pending == 0 && st.Delivered >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the backed-off row never settled: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(fake.received("/push/phone")); n != 0 {
		t.Fatalf("a superseded notification was sent %d times", n)
	}
}

// Each kind's "still true?" rule, against a real project database.
func TestPushCurrentPerKind(t *testing.T) {
	rt, _, _, projectID := newPushServer(t)
	pr, err := rt.EnsureProject(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := pr.db
	current := pushCurrent(db)
	check := func(label string, ev integrations.Event, want bool) {
		t.Helper()
		got, err := current(ctx, ev)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if got != want {
			t.Fatalf("%s: current = %v, want %v", label, got, want)
		}
	}

	cs := reviewableChangeSet(t, db)
	csEv := integrations.Event{Kind: integrations.KindChangeSetReady, InitiativeID: cs.InitiativeID, ChangeSetID: cs.ID}
	check("change set awaiting review", csEv, true)
	if err := db.TransitionChangeSet(ctx, cs.ID, domain.ChangeSetReviewRequired, domain.ChangeSetRejected, ""); err != nil {
		t.Fatal(err)
	}
	check("change set decided", csEv, false)
	check("change set deleted", integrations.Event{Kind: integrations.KindChangeSetReady, ChangeSetID: "missing"}, false)

	iniEv := integrations.Event{Kind: integrations.KindNeedsJudgment, InitiativeID: cs.InitiativeID}
	if err := db.SetInitiativeStatus(ctx, cs.InitiativeID, domain.InitiativeNeedsHumanJudgment, ""); err != nil {
		t.Fatal(err)
	}
	check("initiative in judgment", iniEv, true)
	if err := db.SetInitiativeStatus(ctx, cs.InitiativeID, domain.InitiativeApproved, ""); err != nil {
		t.Fatal(err)
	}
	check("judgment resolved", iniEv, false)
	check("initiative deleted", integrations.Event{Kind: integrations.KindNeedsJudgment, InitiativeID: "missing"}, false)

	req := &domain.Requirement{InitiativeID: cs.InitiativeID, Statement: "s", Priority: "must", Status: domain.RequirementApproved}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkRequirementFailed(ctx, req.ID, ""); err != nil {
		t.Fatal(err)
	}
	reqEv := integrations.Event{Kind: integrations.KindVerifyFailed, InitiativeID: cs.InitiativeID, RequirementCode: req.Code}
	check("requirement failed", reqEv, true)
	if err := db.MarkRequirementVerified(ctx, req.ID, ""); err != nil {
		t.Fatal(err)
	}
	check("requirement re-verified", reqEv, false)

	check("drift is always current", integrations.Event{Kind: integrations.KindOutcomeDrifted, InitiativeID: cs.InitiativeID}, true)
}
