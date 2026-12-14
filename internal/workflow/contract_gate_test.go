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
	"github.com/devarispbrown/idea-harness/internal/roles"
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

// An uncited critical/high finding cannot block (convergence demotes it), so
// it is sent back for a citation instead of being quietly downgraded.
func TestUncitedBlockingFindingRejectedThenAcceptedOnRetry(t *testing.T) {
	fp := scriptedProvider()
	fp.EnqueueResponse("review", `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"no metric","recommendation":"add one"}]}`)
	fp.EnqueueResponse("review", `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"no metric","recommendation":"add one","requirement":"REQ-1"}]}`)
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{Review: config.ReviewConfig{MaxCycles: 1}})

	if _, err := eng.Run(context.Background(), id, "x"); err != nil {
		t.Fatal(err)
	}
	rev := callsFor(fp, "review")
	if len(rev) < 2 {
		t.Fatalf("review calls = %d, want the uncited one retried", len(rev))
	}
	if !strings.Contains(rev[1].System, "finding 1 (high") || !strings.Contains(rev[1].System, "cites nothing") {
		t.Fatalf("retry prompt does not name the uncited finding:\n%s", rev[1].System)
	}
}

// With require_citation off, an uncited blocking finding is legitimate: the
// gate must not second-guess the project's own convergence rules.
func TestUncitedBlockingFindingAllowedWhenCitationNotRequired(t *testing.T) {
	fp := scriptedProvider()
	fp.SetResponse("review", `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"no metric","recommendation":"add one"}]}`)
	off := false
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{Review: config.ReviewConfig{
		MaxCycles: 1, Convergence: config.ConvergenceConfig{RequireCitation: &off}}})

	if _, err := eng.Run(context.Background(), id, "x"); err != nil {
		t.Fatal(err)
	}
	if n := len(callsFor(fp, "review")); n != 1 {
		t.Fatalf("review calls = %d, want 1 (nothing to reject)", n)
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
			if p := contractProblems(name, rule.Schema, obj, config.ConvergenceConfig{}); len(p) > 0 {
				t.Errorf("demo %s output breaks the %s contract: %v", rule.Schema, name, p)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no contract declares outputs")
	}
}
