package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/security"
)

func criteriaFixtureTask(t *testing.T, acs []domain.AcceptanceCriterion) (*Engine, string, domain.Task, domain.Requirement) {
	t.Helper()
	eng, db, iniID, req, _ := newVerifyCheckFixture(t, acs, passingSandbox)
	tasks, err := db.ListTasks(context.Background(), iniID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %v, %v", tasks, err)
	}
	return eng, iniID, tasks[0], *req
}

// The brief names the criteria of the requirement the task implements, with
// their verify commands, and says the task owns whatever they need.
func TestRunPlannerBriefListsTheCriteriaTheTaskOwns(t *testing.T) {
	eng, iniID, task, _ := criteriaFixtureTask(t, []domain.AcceptanceCriterion{
		{Metric: "reverse", Target: "unicode-safe", Condition: "always", Verify: "go test ./... -run '^TestReverse$'", VerifyKind: domain.VerifyCommand},
	})
	brief, err := eng.runPlanner(context.Background(), iniID, task)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Acceptance criteria this task must satisfy",
		"verify `go test ./... -run '^TestReverse$'`",
		"This task is done only when these verify commands pass. Write or change whatever they need, including tests, even if another task in the plan also covers tests.",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief is missing %q:\n%s", want, brief)
		}
	}
}

// A task whose requirements have no verify command gets no criteria section.
func TestRunPlannerBriefOmitsCriteriaWithoutCommands(t *testing.T) {
	eng, iniID, task, _ := criteriaFixtureTask(t, []domain.AcceptanceCriterion{
		{Metric: "m", Target: "t", Condition: "c", VerifyKind: domain.VerifyManual, ManualReason: "needs a browser"},
	})
	brief, err := eng.runPlanner(context.Background(), iniID, task)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(brief, "This task is done only when") {
		t.Fatalf("brief states ownership with no criteria:\n%s", brief)
	}
}

// A secret in a verify command is redacted from the brief.
func TestCriteriaBriefRedactsCommands(t *testing.T) {
	eng, iniID, task, _ := criteriaFixtureTask(t, []domain.AcceptanceCriterion{
		{Metric: "m", Target: "t", Condition: "c", Verify: "test -n sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789", VerifyKind: domain.VerifyCommand},
	})
	_ = iniID
	eng.SetRedactor(security.NewRedactor("sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"))
	got := eng.criteriaBriefSection(context.Background(), task)
	if strings.Contains(got, "abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Fatalf("secret reached the brief:\n%s", got)
	}
}

// The fix-round brief names the failing command and its result, and repeats
// the ownership rule, with autopilot off.
func TestFixRoundBriefNamesTheFailingVerifyCommand(t *testing.T) {
	eng, iniID, task, req := criteriaFixtureTask(t, []domain.AcceptanceCriterion{
		{Metric: "reverse", Target: "unicode-safe", Condition: "always", Verify: "go test ./... -run '^TestReverse$'", VerifyKind: domain.VerifyCommand},
	})
	ctx := context.Background()
	cs := &domain.ChangeSet{InitiativeID: iniID, TaskID: task.ID, PatchDigest: "d"}
	if err := eng.db.CreateChangeSet(ctx, cs); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ from, to domain.ChangeSetStatus }{
		{domain.ChangeSetDraft, domain.ChangeSetChecksRunning},
		{domain.ChangeSetChecksRunning, domain.ChangeSetRejected},
	} {
		if err := eng.db.TransitionChangeSet(ctx, cs.ID, step.from, step.to, "test"); err != nil {
			t.Fatalf("transition %s -> %s: %v", step.from, step.to, err)
		}
	}
	rec := verifyResultRecord{ChangeSetID: cs.ID, Results: []verifyResult{{
		Key: domain.CriterionKey(req.ID, 0), Requirement: req.Code,
		Command: "go test ./... -run '^TestReverse$'", Ran: true, ExitCode: 1,
		Tail: "no tests ran: no test matching -run ^TestReverse$ passed",
	}}}
	if err := eng.putRecord(ctx, verifyResultAggregate, cs.ID, verifyResultEvent, "CHG", rec); err != nil {
		t.Fatal(err)
	}
	rejected, err := eng.db.GetChangeSet(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := eng.priorCheckFeedback(ctx, []domain.ChangeSet{*rejected}).Text
	for _, want := range []string{
		"go test ./... -run '^TestReverse$'` exited 1",
		"no tests ran: no test matching",
		criteriaOwnershipSentence,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("feedback is missing %q:\n%s", want, got)
		}
	}
}
