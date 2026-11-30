package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/review"
)

// The PRD review runs VerifyShellChecks: a bash-only verify command blocks
// the first cycle, and the revision that rewrites it in POSIX sh is approved.
func TestPRDReviewSendsBackABashOnlyVerifyCommand(t *testing.T) {
	fp := scriptedProvider()
	prd := func(verify string) string {
		return `{"summary":"PRD","requirements":[{"statement":"Reverse strings","priority":"must","code":"REQ-1",` +
			`"acceptance_criteria":[{"metric":"tests","target":"3 pass","condition":"go test","verify":` + jsonString(verify) + `,"verify_kind":"command"}]}],` +
			`"decisions":[],"open_questions":[],"risks":[]}`
	}
	fp.EnqueueResponse("prd", prd(`grep -q TestReverse <(cat strutil_test.go)`))
	fp.EnqueueResponse("prd", prd(`go test -run TestReverse ./...`))
	fp.SetResponse("review", `{"findings":[]}`)
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled,
		Review:  config.ReviewConfig{MaxCycles: 3, Rigor: "standard"},
	})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "reverse strings"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	status, err := eng.Run(ctx, ini.ID, ini.Description)
	if err != nil {
		t.Fatal(err)
	}
	if status != domain.InitiativeApproved {
		t.Fatalf("status %q, want approved after the revision", status)
	}
	fs, err := db.ListFindingsByInitiative(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, f := range fs {
		if f.Category == review.VerifyNotPOSIX {
			seen = true
			if f.Advisory || !f.Severity.Blocking() {
				t.Fatalf("verify_not_posix must block: %+v", f)
			}
		}
	}
	if !seen {
		t.Fatal("the PRD review never raised verify_not_posix for <( )")
	}
	reqs, _ := db.ListRequirements(ctx, ini.ID)
	if got := reqs[0].AcceptanceCriteria[0].Verify; got != "go test -run TestReverse ./..." {
		t.Fatalf("revised verify = %q", got)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Real run 13: a criterion verified by `grep -q 'todo.Item{' cmd/todo/main.go`
// passed on unused code the implementer wrote to match. The PRD review sends
// a source-grep verify command back, and the revision that checks behavior is
// approved.
func TestPRDReviewSendsBackASourceGrepVerifyCommand(t *testing.T) {
	fp := scriptedProvider()
	prd := func(verify string) string {
		return `{"summary":"PRD","requirements":[{"statement":"Pick prints an item","priority":"must","code":"REQ-1",` +
			`"acceptance_criteria":[{"metric":"output","target":"one item","condition":"todo pick","verify":` + jsonString(verify) + `,"verify_kind":"command"}]}],` +
			`"decisions":[],"open_questions":[],"risks":[]}`
	}
	fp.EnqueueResponse("prd", prd(`grep -q 'todo.Item{' cmd/todo/main.go`))
	fp.EnqueueResponse("prd", prd(`go run ./cmd/todo pick | grep -Eq '^[0-9]+ '`))
	fp.SetResponse("review", `{"findings":[]}`)
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled,
		Review:  config.ReviewConfig{MaxCycles: 3, Rigor: "standard"},
	})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "pick a random item"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	status, err := eng.Run(ctx, ini.ID, ini.Description)
	if err != nil {
		t.Fatal(err)
	}
	if status != domain.InitiativeApproved {
		t.Fatalf("status %q, want approved after the revision", status)
	}
	fs, _ := db.ListFindingsByInitiative(ctx, ini.ID)
	seen := false
	for _, f := range fs {
		seen = seen || (f.Category == review.VerifySourceGrep && f.Severity.Blocking() && !f.Advisory)
	}
	if !seen {
		t.Fatal("the PRD review never raised a blocking verify_source_grep")
	}
}
