package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	ccontext "github.com/devarispbrown/idea-harness/internal/context"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/schema"
)

// An oversize input is cut under the configured budget, the model is sent the
// cut prompt with its marker, and the cut is recorded as a context bundle.
func TestRunModelCutsOversizeContextAndRecordsIt(t *testing.T) {
	fp := scriptedProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled,
		Review:  config.ReviewConfig{MaxCycles: 3, ContextMaxBytes: ccontext.MinBudgetBytes},
	})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	inputs := []ccontext.Input{
		{Selector: "immutable_policy", Content: "KEEP-THE-POLICY"},
		{Selector: "task", Content: "KEEP-THE-TASK"},
		{Selector: "context_docs", Content: strings.Repeat("doc line\n", 5000)},
	}
	runID, _, err := eng.runModel(ctx, ini.ID, StageFraming, RoleOrchestrator, "idea_brief", schema.IdeaBrief, inputs, "go")
	if err != nil {
		t.Fatal(err)
	}
	calls := fp.Calls()
	sys := calls[len(calls)-1].System
	for _, want := range []string{"KEEP-THE-POLICY", "KEEP-THE-TASK", "[context budget:"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("system prompt missing %q", want)
		}
	}
	var n int
	var transformation string
	err = db.SQL().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(e.transformation),'') FROM context_bundles b
		JOIN context_entries e ON e.bundle_id = b.id WHERE b.run_id = ? AND e.transformation != 'none'`, runID).Scan(&n, &transformation)
	if err != nil || n != 1 || !strings.HasPrefix(transformation, "truncated:orig=") {
		t.Fatalf("cut not recorded: n=%d transformation=%q err=%v", n, transformation, err)
	}
}

// With the default budget a normal-sized call is untouched and records nothing.
func TestRunModelUnderBudgetRecordsNoBundle(t *testing.T) {
	fp := scriptedProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	inputs := []ccontext.Input{
		{Selector: "immutable_policy", Content: "P"},
		{Selector: "task", Content: "T"},
		{Selector: "context_docs", Content: strings.Repeat("doc line\n", 500)},
	}
	if _, _, err := eng.runModel(ctx, ini.ID, StageFraming, RoleOrchestrator, "idea_brief", schema.IdeaBrief, inputs, "go"); err != nil {
		t.Fatal(err)
	}
	if sys := fp.Calls()[0].System; strings.Contains(sys, "[context budget:") {
		t.Fatal("default budget cut a normal-sized prompt")
	}
	var n int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM context_bundles`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expected no bundle, got %d (err=%v)", n, err)
	}
}

// Pin: across a whole run, the default budget leaves every system prompt
// byte-identical to an effectively unbounded one.
func TestDefaultBudgetLeavesRunPromptsByteIdentical(t *testing.T) {
	prompts := func(maxBytes int64) []string {
		fp := scriptedProvider()
		eng, db := newTestEngine(t, fp, config.HarnessConfig{
			Network: config.NetworkDisabled,
			Review:  config.ReviewConfig{MaxCycles: 3, ContextMaxBytes: maxBytes},
		})
		ctx := context.Background()
		ini := &domain.Initiative{Title: "Usage-based billing", Description: "build it"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Run(ctx, ini.ID, ini.Description); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range fp.Calls() {
			out = append(out, c.System)
		}
		return out
	}
	def, unbounded := prompts(0), prompts(ccontext.MaxBudgetBytes)
	if len(def) == 0 || len(def) != len(unbounded) {
		t.Fatalf("call counts differ: %d vs %d", len(def), len(unbounded))
	}
	for i := range def {
		if def[i] != unbounded[i] || strings.Contains(def[i], "[context budget:") {
			t.Fatalf("call %d differs under the default budget", i)
		}
	}
}

// A call that fails after a cut still has its bundle recorded.
func TestCutIsRecordedWhenTheCallFails(t *testing.T) {
	fp := scriptedProvider()
	fp.EnqueueError("idea_brief", errors.New("invalid api key"))
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled,
		Review:  config.ReviewConfig{MaxCycles: 3, ContextMaxBytes: ccontext.MinBudgetBytes},
	})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	inputs := []ccontext.Input{
		{Selector: "immutable_policy", Content: "P"},
		{Selector: "task", Content: "T"},
		{Selector: "context_docs", Content: strings.Repeat("doc line\n", 5000)},
	}
	runID, _, err := eng.runModel(ctx, ini.ID, StageFraming, RoleOrchestrator, "idea_brief", schema.IdeaBrief, inputs, "go")
	if err == nil {
		t.Fatal("expected the call to fail")
	}
	var n int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM context_bundles WHERE run_id = ?`, runID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("bundle not recorded on failure: n=%d err=%v", n, err)
	}
}
