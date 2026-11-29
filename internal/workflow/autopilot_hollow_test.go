package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestVerifyHollowRequested: the change-set reviewer is told to check that a
// test a verify command runs asserts the criterion, as a blocking finding with
// the category verify_hollow, and is shown the criteria and their commands to
// check it against.
func TestVerifyHollowRequested(t *testing.T) {
	ctx := context.Background()
	prompt := roleSystemPrompt("adversarial_reviewer")
	// The check is asked for only when a criterion has a verify command, so the
	// reviewer's standing prompt does not carry it (review #4).
	if strings.Contains(prompt, "verify_hollow") {
		t.Fatalf("the standing reviewer prompt asks for verify_hollow regardless of verify commands:\n%s", prompt)
	}

	acs := []domain.AcceptanceCriterion{
		{Metric: "rows", Target: "all", Condition: "per export", Verify: "go test ./export -run TestRows", VerifyKind: domain.VerifyCommand},
		{Metric: "look", Target: "right", Condition: "to a person", VerifyKind: domain.VerifyManual, ManualReason: "a person judges"},
	}
	eng, db, iniID, _, _ := newVerifyCheckFixture(t, acs, passingSandbox)
	tasks, err := db.ListTasks(ctx, iniID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %d, %v", len(tasks), err)
	}
	cs := &domain.ChangeSet{InitiativeID: iniID, TaskID: tasks[0].ID, PatchDigest: "d", Status: domain.ChangeSetDraft}
	if err := db.CreateChangeSet(ctx, cs); err != nil {
		t.Fatal(err)
	}
	in := eng.verifyHollowInputs(ctx, cs)
	if len(in) != 1 || !strings.Contains(in[0].Content, "verify_hollow") || !strings.Contains(in[0].Content, "blocking finding") || !strings.Contains(in[0].Content, "go test ./export -run TestRows") ||
		!strings.Contains(in[0].Content, "verify_weak_command") || !strings.Contains(in[0].Content, "advisory") ||
		!strings.Contains(in[0].Content, "cannot fail") || !strings.Contains(in[0].Content, "compiler already enforces") ||
		!strings.Contains(in[0].Content, `metric "rows"`) || strings.Contains(in[0].Content, "a person judges") {
		t.Fatalf("inputs = %+v; want the machine-checked criterion and its command, and not the manual one", in)
	}
}
