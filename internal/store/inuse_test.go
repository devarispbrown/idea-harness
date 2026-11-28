package store

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

func TestHasObjectivesAndRemoteRuns(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	for name, f := range map[string]func(context.Context) (bool, error){"objectives": db.HasObjectives, "remote runs": db.HasRemoteRuns} {
		if has, err := f(ctx); err != nil || has {
			t.Fatalf("%s on an empty project: %v %v", name, has, err)
		}
	}

	fx := newOutcomeFixture(t)
	if has, err := fx.db.HasObjectives(ctx); err != nil || !has {
		t.Fatalf("an objective in any initiative counts: %v %v", has, err)
	}

	if _, _, err := fx.db.CreateRemoteRun(ctx, domain.RemoteRun{Executor: "openhands", IdempotencyKey: "k1",
		InitiativeID: fx.ini.ID, TaskID: "t1", Attempt: 1, ServerURL: "http://x"}); err != nil {
		t.Fatal(err)
	}
	if has, err := fx.db.HasRemoteRuns(ctx); err != nil || !has {
		t.Fatalf("a past remote run counts: %v %v", has, err)
	}
}
