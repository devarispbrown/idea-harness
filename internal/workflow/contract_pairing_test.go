package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

func finding(sev, category, text string, extra map[string]string) map[string]any {
	f := map[string]any{"severity": sev, "confidence": "high", "category": category, "finding": text, "recommendation": "fix it"}
	for k, v := range extra {
		f[k] = v
	}
	return f
}

func reviewJSON(fs ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"findings": fs})
	return string(b)
}

const handlerOriginal = "The handler panics when the request body is empty because it dereferences a nil pointer"

// Adding a citation rewords a finding. A correctly cited retry must be taken
// as the fix, not mistaken for a dropped blocker.
func TestRewordedCitedRetryIsAccepted(t *testing.T) {
	first := reviewJSON(finding("high", "crash", handlerOriginal, nil))
	cases := map[string]string{
		"path prefix and rewording": reviewJSON(finding("high", "crash", "handler.go: the handler panics on an empty request body (nil pointer dereference)", map[string]string{"path": "handler.go"})),
		"line prefix":               reviewJSON(finding("high", "crash", "In handler.go line 42, the handler panics when the request body is empty because it dereferences a nil pointer", map[string]string{"path": "handler.go"})),
		"code appended":             reviewJSON(finding("high", "crash", handlerOriginal+" (REQ-2)", nil)),
	}
	for name, second := range cases {
		t.Run(name, func(t *testing.T) {
			p := &seqProvider{steps: []seqStep{{raw: first}, {raw: second}}}
			eng, _, id := newSeqEngine(t, p)
			outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
			if err != nil {
				t.Fatal(err)
			}
			if p.n() != 2 {
				t.Fatalf("calls = %d, want 2: the cited retry was rejected as a dropped finding", p.n())
			}
			findings := parse(t, obj)
			outcome.note(findings)
			if len(findings) != 1 || findings[0].Note != "" {
				t.Fatalf("findings = %+v; want the cited one, with no note", findings)
			}
		})
	}
}

// A retry that returns nothing has dropped the blocker and falls back.
func TestGenuineDropStillFallsBack(t *testing.T) {
	p := &seqProvider{steps: []seqStep{{raw: reviewJSON(finding("high", "crash", handlerOriginal, nil))}, {raw: `{"findings":[]}`}, {raw: `{"findings":[]}`}}}
	eng, _, id := newSeqEngine(t, p)
	outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatal(err)
	}
	findings := parse(t, obj)
	outcome.note(findings)
	if len(findings) != 1 || !strings.Contains(findings[0].Note, "did not cite") {
		t.Fatalf("findings = %+v", findings)
	}
}

// Two findings that come back in the other order still pair up, so both
// count as cited and nothing is dropped.
func TestReorderedFindingsPairCorrectly(t *testing.T) {
	a := finding("high", "crash", handlerOriginal, nil)
	b := finding("critical", "security", "The upload endpoint writes user-supplied file names to disk without any sanitising", nil)
	aCited := finding("high", "crash", handlerOriginal, map[string]string{"path": "handler.go"})
	bCited := finding("critical", "security", "The upload endpoint writes user-supplied file names to disk without any sanitising", map[string]string{"path": "upload.go"})
	p := &seqProvider{steps: []seqStep{{raw: reviewJSON(a, b)}, {raw: reviewJSON(bCited, aCited)}}}
	eng, _, id := newSeqEngine(t, p)
	outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.n() != 2 {
		t.Fatalf("calls = %d, want 2", p.n())
	}
	findings := parse(t, obj)
	outcome.note(findings)
	for _, f := range findings {
		if f.Note != "" {
			t.Errorf("unexpected note on %q: %q", f.Finding, f.Note)
		}
	}

	pv := findingViews(map[string]any{"findings": []any{a, b}})
	nv := findingViews(map[string]any{"findings": []any{bCited, aCited}})
	if pairs := pairFindings(pv, nv); pairs[0] != 1 || pairs[1] != 0 {
		t.Fatalf("pairs = %v, want the reorder 0->1, 1->0", pairs)
	}
}

// Lowering the severity while rewording is still recognised as the same
// finding, and noted.
func TestRewordedDowngradeIsNoted(t *testing.T) {
	first := reviewJSON(finding("high", "crash", handlerOriginal, nil))
	second := reviewJSON(finding("medium", "crash", "handler.go: the handler panics on an empty request body (nil pointer dereference)", nil))
	p := &seqProvider{steps: []seqStep{{raw: first}, {raw: second}}}
	eng, _, id := newSeqEngine(t, p)
	outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatal(err)
	}
	findings := parse(t, obj)
	outcome.note(findings)
	if !strings.Contains(findings[0].Note, "raised as high, then lowered to medium") {
		t.Fatalf("note = %q", findings[0].Note)
	}
}

// A superseded requirement's code is stale and must not be offered as
// something to cite.
func TestCitationInputsSkipSupersededRequirements(t *testing.T) {
	eng, id := newGateInitiative(t, scriptedProvider(), config.HarnessConfig{})
	ctx := context.Background()
	old := &domain.Requirement{InitiativeID: id, Statement: "old behaviour", Priority: domain.PriorityMust}
	cur := &domain.Requirement{InitiativeID: id, Statement: "current behaviour", Priority: domain.PriorityMust}
	for _, r := range []*domain.Requirement{old, cur} {
		if err := eng.db.CreateRequirement(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	task := &domain.Task{InitiativeID: id, Title: "t", Statement: "s", Priority: domain.PriorityMust}
	if err := eng.db.CreateTaskMulti(ctx, task, []string{old.ID, cur.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if err := eng.db.SupersedeRequirementsExcept(ctx, id, "revised", []string{cur.ID}); err != nil {
		t.Fatal(err)
	}
	// SupersedeRequirementsExcept also sets status=removed, and
	// implementedRequirements already drops removed requirements, so on its
	// own this fixture never reaches the activeRequirements filter in
	// changeSetCitationInputs. Put the old requirement in the state that only
	// that filter guards: superseded_by set, status not removed.
	if _, err := eng.db.SQL().ExecContext(ctx, `UPDATE requirements SET status = ? WHERE id = ?`, domain.RequirementApproved, old.ID); err != nil {
		t.Fatal(err)
	}
	if reqs, err := eng.implementedRequirements(ctx, &domain.ChangeSet{InitiativeID: id, TaskID: task.ID}); err != nil || len(reqs) != 2 {
		t.Fatalf("fixture must reach the filter: implementedRequirements = %d (err %v), want 2", len(reqs), err)
	}
	ins := eng.changeSetCitationInputs(ctx, &domain.ChangeSet{InitiativeID: id, TaskID: task.ID})
	if len(ins) != 1 {
		t.Fatalf("inputs = %d", len(ins))
	}
	got := ins[0].Content
	if strings.Contains(got, "old behaviour") || !strings.Contains(got, "current behaviour") {
		t.Fatalf("citation input must list only the live requirement:\n%s", got)
	}
}
