package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/review"
	"github.com/devarispbrown/idea-harness/internal/roles"
	"github.com/devarispbrown/idea-harness/internal/schema"
)

const emptyPRD = `{"summary":"PRD","requirements":[],"decisions":[],"open_questions":[],"risks":[]}`

func callsFor(fp *model.FakeProvider, schemaName string) []model.Request {
	var out []model.Request
	for _, c := range fp.Calls() {
		if c.JSONSchemaName == schemaName {
			out = append(out, c)
		}
	}
	return out
}

func newGateInitiative(t *testing.T, fp *model.FakeProvider, cfg config.HarnessConfig) (*Engine, string) {
	t.Helper()
	cfg.Network = config.NetworkDisabled
	eng, db := newTestEngine(t, fp, cfg)
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(context.Background(), ini); err != nil {
		t.Fatal(err)
	}
	return eng, ini.ID
}

// A PRD with no requirements satisfies the JSON schema ([] is present) but not
// the product_manager contract. It is rejected with a message naming the field,
// and the retry's output is the one accepted.
func TestMissingArtifactRejectedThenAcceptedOnRetry(t *testing.T) {
	fp := scriptedProvider()
	fp.EnqueueResponse("prd", emptyPRD)
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{})

	status, err := eng.Run(context.Background(), id, "x")
	if err != nil {
		t.Fatal(err)
	}
	if status != domain.InitiativeApproved {
		t.Fatalf("status = %q, want approved after the retry", status)
	}
	prd := callsFor(fp, "prd")
	if len(prd) != 2 {
		t.Fatalf("prd model calls = %d, want 2 (rejected, then accepted)", len(prd))
	}
	if !strings.Contains(prd[1].System, `the "requirements" field is required and must not be empty`) {
		t.Fatalf("retry prompt does not name what is missing:\n%s", prd[1].System)
	}
	if strings.Contains(prd[0].System, "role contract") {
		t.Fatal("the first attempt must carry no corrective message")
	}
}

const (
	uncitedBlocking = `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"it breaks","recommendation":"fix it"}]}`
	citedBlocking   = `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"it breaks","recommendation":"fix it","path":"main.go"}]}`
)

func runChangeSetReview(eng *Engine, id string) (map[string]any, error) {
	_, obj, err := eng.runModel(context.Background(), id, StageReview, RoleAdversarialReviewer,
		ChangeSetReviewSchemaName, schema.Review, nil, "Adversarial review of change set.")
	return obj, err
}

// A change-set reviewer's critical/high finding must cite a path or a
// requirement code. Convergence has no demotion for an uncited change-set
// finding (it blocks), so the gate sends it back for a citation.
func TestUncitedBlockingFindingRejectedThenAcceptedOnRetry(t *testing.T) {
	fp := scriptedProvider()
	fp.EnqueueResponse(ChangeSetReviewSchemaName, uncitedBlocking)
	fp.EnqueueResponse(ChangeSetReviewSchemaName, citedBlocking)
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{})

	obj, err := runChangeSetReview(eng, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := objSlice(obj["findings"]); len(got) != 1 || str(got[0]["path"]) != "main.go" {
		t.Fatalf("the retried, cited output must be the one accepted: %v", obj)
	}
	calls := callsFor(fp, ChangeSetReviewSchemaName)
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	if !strings.Contains(calls[1].System, "finding 1 (high") || !strings.Contains(calls[1].System, "cites nothing") {
		t.Fatalf("retry prompt does not name the uncited finding:\n%s", calls[1].System)
	}
}

// When the reviewer never cites, the output is accepted after the existing
// attempt bound, unchanged: the finding blocks exactly as it did before the
// gate. A failed run would turn a real blocker into a stall, and demoting it
// could let a real bug through, so neither happens; a note says what occurred.
func TestUncitedBlockingFindingFallsBackAfterRetries(t *testing.T) {
	fp := scriptedProvider()
	fp.SetResponse(ChangeSetReviewSchemaName, uncitedBlocking)
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{})

	obj, err := runChangeSetReview(eng, id)
	if err != nil {
		t.Fatalf("an uncited blocking finding must not fail the review: %v", err)
	}
	if n := len(callsFor(fp, ChangeSetReviewSchemaName)); n != 3 {
		t.Fatalf("calls = %d, want the existing bound of 3", n)
	}
	findings, err := review.ParseFindings("run", "change_set", "cs", obj)
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings = %v, err = %v; the last output must be accepted as is", findings, err)
	}
	f := findings[0]
	if f.Severity != domain.SeverityHigh || f.Advisory {
		t.Fatalf("the finding must still block: severity=%q advisory=%v", f.Severity, f.Advisory)
	}
	noteUncitedFindings(RoleAdversarialReviewer, ChangeSetReviewSchemaName, obj, findings, config.ConvergenceConfig{})
	if !strings.Contains(findings[0].Note, "did not cite") || !strings.Contains(findings[0].Note, "after 3 attempts") {
		t.Fatalf("note = %q, want it to say the reviewer did not cite after 3 attempts", findings[0].Note)
	}
	if findings[0].Advisory {
		t.Fatal("noting must not demote the finding")
	}
}

// With require_citation off, an uncited blocking finding is legitimate: the
// gate must not second-guess the project's own convergence rules.
func TestUncitedBlockingFindingAllowedWhenCitationNotRequired(t *testing.T) {
	fp := scriptedProvider()
	fp.SetResponse(ChangeSetReviewSchemaName, uncitedBlocking)
	off := false
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{Review: config.ReviewConfig{
		Convergence: config.ConvergenceConfig{RequireCitation: &off}}})

	if _, err := runChangeSetReview(eng, id); err != nil {
		t.Fatal(err)
	}
	if n := len(callsFor(fp, ChangeSetReviewSchemaName)); n != 1 {
		t.Fatalf("calls = %d, want 1 (nothing to reject)", n)
	}
}

// PRD and plan reviews are deliberately not gated: the convergence classifier
// already records an uncited blocking finding there as advisory, with a note
// and telemetry (see the eval suite's scope_creep scenario).
func TestPRDReviewUncitedFindingStillDemotedNotRejected(t *testing.T) {
	fp := scriptedProvider()
	fp.SetResponse("review", `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"scope creep","recommendation":"add SSO"}]}`)
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{Review: config.ReviewConfig{MaxCycles: 3}})

	status, err := eng.Run(context.Background(), id, "x")
	if err != nil || status != domain.InitiativeApproved {
		t.Fatalf("status=%q err=%v, want approved with the finding advisory", status, err)
	}
	if n := len(callsFor(fp, "review")); n != 1 {
		t.Fatalf("review calls = %d, want 1", n)
	}
}

// When every attempt breaks the contract the step fails with the reason, not a
// silent pass, and spends exactly the existing attempt bound.
func TestExhaustedContractRetriesFailWithReason(t *testing.T) {
	fp := scriptedProvider()
	fp.SetResponse("prd", emptyPRD)
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{})

	status, err := eng.Run(context.Background(), id, "x")
	if err == nil || status != domain.InitiativeFailed {
		t.Fatalf("status=%q err=%v, want a failed run", status, err)
	}
	var cv *ContractViolationError
	if !errors.As(err, &cv) {
		t.Fatalf("error %q does not wrap a ContractViolationError", err)
	}
	for _, want := range []string{"product_manager role contract", `"requirements"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("failure reason %q lacks %q", err, want)
		}
	}
	if n := len(callsFor(fp, "prd")); n != 3 {
		t.Fatalf("prd calls = %d, want the existing bound of 3", n)
	}
}

// A conforming output is untouched: one call, no corrective text anywhere.
func TestValidOutputPassesThroughUntouched(t *testing.T) {
	fp := scriptedProvider()
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{})

	if _, err := eng.Run(context.Background(), id, "x"); err != nil {
		t.Fatal(err)
	}
	for _, schemaName := range []string{"idea_brief", "research_brief", "prd", "review"} {
		calls := callsFor(fp, schemaName)
		if len(calls) != 1 {
			t.Errorf("%s calls = %d, want 1", schemaName, len(calls))
		}
		for _, c := range calls {
			if strings.Contains(c.System, "role contract") {
				t.Errorf("%s prompt carries a corrective message for a valid output", schemaName)
			}
		}
	}
}

// The demo provider is what CI, smoke and the guides run on: every output it
// produces for a contract-bound schema must satisfy that contract.
func TestDemoProviderSatisfiesEveryContract(t *testing.T) {
	fp := model.NewFakeProvider()
	checked := 0
	for _, name := range roles.Names() {
		for _, rule := range roles.Must(name).Outputs {
			resp, err := fp.Complete(context.Background(), model.Request{
				JSONSchemaName: rule.Schema,
				Messages:       []model.Message{{Role: "user", Content: "demo idea"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(resp.RawJSON), &obj); err != nil {
				t.Fatalf("%s/%s: %v", name, rule.Schema, err)
			}
			if p := contractCheck(name, rule.Schema, obj, config.ConvergenceConfig{}).Problems(); len(p) > 0 {
				t.Errorf("demo %s output breaks the %s contract: %v", rule.Schema, name, p)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no contract declares outputs")
	}
}
