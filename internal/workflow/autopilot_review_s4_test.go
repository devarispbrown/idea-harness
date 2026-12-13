package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

func demoRun(t *testing.T, f *apFix, ap config.AutopilotConfig) string {
	t.Helper()
	ctx := context.Background()
	ini := &domain.Initiative{Title: "Recipe app", Description: "A recipe sharing app"}
	if err := f.db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	// With prd_gate the finished PRD waits for a person (needs_human_judgment).
	if status, err := f.eng.Run(ctx, ini.ID, ini.Description); err != nil ||
		(status != domain.InitiativeApproved && !ap.PRDGate && f.eng.AutopilotConfig().PRDGate == false) {
		t.Fatalf("Run = %s, %v", status, err)
	}
	return ini.ID
}

func openQuestions(t *testing.T, f *apFix, id string) int {
	t.Helper()
	qs, err := f.db.ListQuestions(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, q := range qs {
		if q.Status == domain.QuestionOpen {
			n++
		}
	}
	return n
}

// TestAutopilotAnswersTheIntakeQuestions: with no prd_gate, autopilot answers
// the PRD's open questions itself (recorded as autopilot), so the zero-touch
// demo leaves exactly one thing for a person: the criterion that needs one.
func TestAutopilotAnswersTheIntakeQuestions(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"unused"}, nil)
	id := demoRun(t, f, config.AutopilotConfig{})
	if openQuestions(t, f, id) == 0 {
		t.Skip("the demo model raised no open questions; nothing to answer")
	}
	res, err := f.eng.DriveAutopilot(ctx, id)
	if err != nil || res.Outcome != DriveComplete {
		t.Fatalf("DriveAutopilot = %+v, %v", res, err)
	}
	if n := openQuestions(t, f, id); n != 0 {
		t.Fatalf("%d questions are still open", n)
	}
	for _, a := range eventActors(t, f.db, "question", "question.answered") {
		_ = a
	}
	var human int
	if err := f.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = 'question.answered' AND actor = ?`, store.HumanActor).Scan(&human); err != nil || human != 0 {
		t.Fatalf("%d answers recorded as a person, %v", human, err)
	}
	var byAutopilot int
	if err := f.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = 'question.answered' AND actor = ?`, store.ActorAutopilot).Scan(&byAutopilot); err != nil || byAutopilot == 0 {
		t.Fatalf("no answer recorded as autopilot (%d), %v", byAutopilot, err)
	}
	items, err := f.eng.Inbox(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != "manual_criterion" {
		t.Fatalf("the zero-touch inbox = %+v, want exactly the one manual criterion", items)
	}
	if rep := f.eng.mustReport(t, id); rep.InboxCount != 1 {
		t.Fatalf("the report counts %d items, want 1", rep.InboxCount)
	}
}

func (e *Engine) mustReport(t *testing.T, id string) *AutopilotReport {
	t.Helper()
	rep, err := e.AutopilotReport(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// With prd_gate the questions are a person's.
func TestAutopilotLeavesQuestionsAtThePRDGate(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{PRDGate: true}, []string{"unused"}, nil)
	id := demoRun(t, f, config.AutopilotConfig{})
	before := openQuestions(t, f, id)
	f.eng.apAnswerQuestions(context.Background(), id)
	if got := openQuestions(t, f, id); got != before {
		t.Fatalf("open questions went from %d to %d with prd_gate on", before, got)
	}
}

// A finished initiative lists no question, decision or finding, and a failed
// one lists only its failure with the retry.
func TestAutopilotInboxSkipsFinishedInitiatives(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	q := &domain.Question{InitiativeID: f.iniID, Question: "late question", Status: domain.QuestionOpen}
	if err := f.db.CreateQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	items, _ := f.eng.Inbox(ctx, f.iniID)
	for _, it := range items {
		if it.Kind == "question" || it.Kind == "decision" {
			t.Fatalf("a complete initiative lists %+v", it)
		}
	}
	if len(items) != 1 || items[0].Kind != "manual_criterion" {
		t.Fatalf("items = %+v, want only the manual criterion", items)
	}
	if err := f.db.FailInitiative(ctx, f.iniID, "boom"); err != nil {
		t.Fatal(err)
	}
	if items, _ := f.eng.Inbox(ctx, f.iniID); len(items) != 1 || items[0].Kind != "failed" {
		t.Fatalf("a failed initiative lists %+v, want only the failure", items)
	}
}

// Ids are unique per project: two initiatives that both have a DEC-1 do not
// collide, and the created_at of an item is its own.
func TestAutopilotInboxIDsAreUniquePerProject(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	other := &domain.Initiative{Title: "Other", Description: "Other"}
	if err := f.db.CreateInitiative(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.iniID, other.ID} {
		d := &domain.Decision{InitiativeID: id, Code: "DEC-1", Type: "product", Question: "Which?", Options: []string{"a", "b"}, Status: domain.DecisionOpen}
		if err := f.db.CreateDecision(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	items, err := f.eng.Inbox(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, it := range items {
		if seen[it.ID] {
			t.Fatalf("duplicate id %q", it.ID)
		}
		seen[it.ID] = true
		if !strings.HasPrefix(it.ID, it.InitiativeID+":") {
			t.Errorf("id %q is not prefixed by its initiative %q", it.ID, it.InitiativeID)
		}
	}
	if !seen[f.iniID+":decision:DEC-1"] || !seen[other.ID+":decision:DEC-1"] {
		t.Fatalf("ids = %v", seen)
	}
}

// A manual criterion's created_at is when it started waiting, not the
// initiative's last update; the action says it covers the requirement.
func TestAutopilotInboxManualItem(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	items, _ := f.eng.Inbox(ctx, f.iniID)
	m := items[0]
	if m.Kind != "manual_criterion" || !strings.HasPrefix(m.Actions[0].Label, "Mark all criteria of REQ-1") {
		t.Fatalf("manual item = %+v", m)
	}
	ini, _ := f.db.GetInitiative(ctx, f.iniID)
	if !m.CreatedAt.Before(ini.UpdatedAt) && m.CreatedAt.Equal(ini.UpdatedAt) {
		t.Fatal("created_at is the initiative's updated_at, not the item's own time")
	}
}

// A release can be discarded only once the run has ended.
func TestAutopilotDiscardNeedsAFinishedRun(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if _, err := f.eng.EnsureAutopilotWorkspace(ctx, f.iniID); err != nil {
		t.Fatal(err)
	}
	if err := f.eng.DiscardRelease(ctx, f.iniID); !errors.Is(err, ErrRunNotFinished) {
		t.Fatalf("discard of a run that has not ended = %v, want ErrRunNotFinished", err)
	}
}

// approve --pr says why before it tries: nothing to review, or already merged.
func TestAutopilotApprovePRRefusals(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if _, err := f.eng.EnsureAutopilotWorkspace(ctx, f.iniID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.eng.ApproveRelease(ctx, f.iniID, true); !errors.Is(err, ErrNothingToReview) {
		t.Fatalf("a branch with no commits = %v, want ErrNothingToReview", err)
	}

	g := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A"}, nil)
	if res := g.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	if _, err := g.eng.ApproveRelease(ctx, g.iniID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.eng.ApproveRelease(ctx, g.iniID, true); !errors.Is(err, ErrAlreadyMerged) {
		t.Fatalf("a merged branch = %v, want ErrAlreadyMerged", err)
	}
}

// Resuming a parked task is a person's act, journaled as one; the driver never
// unparks by itself.
func TestAutopilotResumeIsJournaledAsAPerson(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerRelease: 10}, []string{"A"}, nil)
	f.tests = func(string, int) bool { return false }
	if res := f.drive(); res.Outcome != DriveParked {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	var autopilotUnparks int
	if err := f.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = 'autopilot.unpark'`).Scan(&autopilotUnparks); err != nil || autopilotUnparks != 0 {
		t.Fatalf("%d unpark events before anyone resumed: %v", autopilotUnparks, err)
	}
	if err := f.eng.ResumeAutopilot(ctx, f.iniID, ""); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.SQL().Query(`SELECT actor FROM events WHERE event_type = 'autopilot.unpark'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		n++
		if a != store.HumanActor {
			t.Errorf("an unpark was recorded as %q, want the person", a)
		}
	}
	if n == 0 {
		t.Fatal("resuming journaled no unpark")
	}
}

// IsDriven reads the journal without loading it.
func TestAutopilotIsDriven(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if f.eng.IsDriven(ctx, f.iniID) {
		t.Fatal("a fresh initiative is driven")
	}
	f.eng.apAppend(ctx, f.iniID, apEvStarted, apRecord{})
	if !f.eng.IsDriven(ctx, f.iniID) {
		t.Fatal("an initiative with a journal is not driven")
	}
}

// A run that failed before anything was built leaves a release branch with no
// commits of its own. git calls that branch merged (it is an ancestor of the
// start branch), and approve used to answer "✓ merged into your branch" for
// it (real run 21, an Ollama run whose first task timed out). It now says
// there is nothing to merge.
func TestApproveReleaseWithNothingBuiltRefuses(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if _, err := f.eng.EnsureAutopilotWorkspace(ctx, f.iniID); err != nil {
		t.Fatal(err)
	}
	out, err := f.eng.ApproveRelease(ctx, f.iniID, false)
	if !errors.Is(err, ErrNothingToMerge) {
		t.Fatalf("approve with nothing built = %+v, %v; want ErrNothingToMerge", out, err)
	}
}
