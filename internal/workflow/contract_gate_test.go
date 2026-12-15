package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/blob"
	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/review"
	"github.com/devarispbrown/idea-harness/internal/roles"
	"github.com/devarispbrown/idea-harness/internal/schema"
	"github.com/devarispbrown/idea-harness/internal/store"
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

// seqStep is one scripted provider answer: a reply, or an error. hook, when
// set, runs inside the call (to change state mid-run).
type seqStep struct {
	raw   string
	err   error
	hook  func()
	model string
}

// seqProvider answers calls in order, which FakeProvider cannot do for a mix
// of replies and errors (its error queue is always consulted first).
type seqProvider struct {
	mu    sync.Mutex
	steps []seqStep
	calls []model.Request
}

func (p *seqProvider) Name() string                     { return "seq" }
func (p *seqProvider) Capabilities() model.Capabilities { return model.Capabilities{} }
func (p *seqProvider) Complete(_ context.Context, req model.Request) (model.Response, error) {
	p.mu.Lock()
	i := len(p.calls)
	p.calls = append(p.calls, req)
	var st seqStep
	if i < len(p.steps) {
		st = p.steps[i]
	} else {
		st = p.steps[len(p.steps)-1]
	}
	p.mu.Unlock()
	if st.hook != nil {
		st.hook()
	}
	if st.err != nil {
		return model.Response{}, st.err
	}
	actual := st.model
	if actual == "" {
		actual = "seq"
	}
	return model.Response{RawJSON: st.raw, Text: st.raw, ActualModel: actual}, nil
}
func (p *seqProvider) n() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.calls) }

func newSeqEngine(t *testing.T, p model.Provider) (*Engine, *store.DB, string) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	blobs, err := blob.New(filepath.Join(t.TempDir(), "blobs"), nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := model.NewRegistry("idea-harness-default")
	reg.Add("idea-harness-default", p)
	eng := New(db, blobs, reg, config.HarnessConfig{Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}}, nil)
	eng.SetRawBlobs(blobs)
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(context.Background(), ini); err != nil {
		t.Fatal(err)
	}
	return eng, db, ini.ID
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
	uncitedBlocking = `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"it breaks on empty input","recommendation":"fix it"}]}`
	citedBlocking   = `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"it breaks on empty input","recommendation":"fix it","path":"main.go"}]}`
	loweredFinding  = `{"findings":[{"severity":"medium","confidence":"high","category":"x","finding":"it breaks on empty input","recommendation":"fix it"}]}`
	notJSON         = `not json`
)

func runChangeSetReview(ctx context.Context, eng *Engine, id string) (*contractOutcome, map[string]any, error) {
	ctx, outcome := withContractOutcome(ctx)
	_, obj, err := eng.runModel(ctx, id, StageReview, RoleAdversarialReviewer,
		ChangeSetReviewSchemaName, schema.Review, nil, "Adversarial review of change set.")
	return outcome, obj, err
}

func parse(t *testing.T, obj map[string]any) []domain.Finding {
	t.Helper()
	f, err := review.ParseFindings("run", "change_set", "cs", obj)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// A change-set reviewer's critical/high finding must cite a path or a
// requirement code. The gate sends it back for a citation, and the
// corrective text never offers lowering the severity as a way out.
func TestUncitedBlockingFindingRejectedThenAcceptedOnRetry(t *testing.T) {
	p := &seqProvider{steps: []seqStep{{raw: uncitedBlocking}, {raw: citedBlocking}}}
	eng, _, id := newSeqEngine(t, p)

	_, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := objSlice(obj["findings"]); len(got) != 1 || str(got[0]["path"]) != "main.go" {
		t.Fatalf("the retried, cited output must be the one accepted: %v", obj)
	}
	if p.n() != 2 {
		t.Fatalf("calls = %d, want 2", p.n())
	}
	sys := p.calls[1].System
	if !strings.Contains(sys, "finding 1 (high") || !strings.Contains(sys, "cites nothing usable") {
		t.Fatalf("retry prompt does not name the uncited finding:\n%s", sys)
	}
	if strings.Contains(sys, "lower its severity") || strings.Contains(sys, "to medium") {
		t.Fatalf("the corrective text must not offer a downgrade:\n%s", sys)
	}
}

// When the reviewer never cites, the output is accepted after the existing
// attempt bound, unchanged: the finding blocks exactly as it did before the
// gate, and a note says what occurred.
func TestUncitedBlockingFindingFallsBackAfterRetries(t *testing.T) {
	p := &seqProvider{steps: []seqStep{{raw: uncitedBlocking}}}
	eng, _, id := newSeqEngine(t, p)

	outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatalf("an uncited blocking finding must not fail the review: %v", err)
	}
	if p.n() != 3 {
		t.Fatalf("calls = %d, want the existing bound of 3", p.n())
	}
	findings := parse(t, obj)
	if len(findings) != 1 || findings[0].Severity != domain.SeverityHigh || findings[0].Advisory {
		t.Fatalf("the finding must still block: %+v", findings)
	}
	outcome.note(findings)
	if n := findings[0].Note; !strings.Contains(n, "did not cite") || !strings.Contains(n, "after 3 attempt(s)") {
		t.Fatalf("note = %q", n)
	}
	if findings[0].Advisory {
		t.Fatal("noting must not demote the finding")
	}
}

// The usable-but-uncited output from attempt 1 is what main would have
// accepted. Later attempts that produce nothing usable must not turn it into
// a failed review.
func TestUncitedOutputSurvivesAFailingLaterAttempt(t *testing.T) {
	cases := []struct {
		name  string
		steps []seqStep
		calls int
		after string
	}{
		{"bad json twice", []seqStep{{raw: uncitedBlocking}, {raw: notJSON}, {raw: notJSON}}, 3, "after 3 attempt(s)"},
		{"empty output", []seqStep{{raw: uncitedBlocking}, {raw: " "}, {raw: " "}}, 3, "after 3 attempt(s)"},
		{"uncited then transient error on the last attempt", []seqStep{{raw: uncitedBlocking}, {raw: uncitedBlocking}, {err: errors.New("status 503: overloaded")}}, 3, "after 3 attempt(s)"},
		{"truncated on the last attempt", []seqStep{{raw: uncitedBlocking}, {raw: uncitedBlocking}, {err: model.ErrTruncated}}, 3, "after 3 attempt(s)"},
		{"hard provider error on attempt 2", []seqStep{{raw: uncitedBlocking}, {err: errors.New("status 400: bad request")}}, 2, "after 2 attempt(s)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &seqProvider{steps: c.steps}
			eng, _, id := newSeqEngine(t, p)
			outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
			if err != nil {
				t.Fatalf("main accepted attempt 1; the review must not fail: %v", err)
			}
			if p.n() != c.calls {
				t.Fatalf("calls = %d, want %d", p.n(), c.calls)
			}
			findings := parse(t, obj)
			if len(findings) != 1 || findings[0].Severity != domain.SeverityHigh {
				t.Fatalf("findings = %+v", findings)
			}
			outcome.note(findings)
			if !strings.Contains(findings[0].Note, c.after) {
				t.Fatalf("note = %q, want it to say %q", findings[0].Note, c.after)
			}
		})
	}
}

// A budget refusal before a retry must not lose the usable first output.
func TestUncitedOutputSurvivesABudgetRefusal(t *testing.T) {
	var eng *Engine
	var db *store.DB
	var id string
	p := &seqProvider{}
	p.steps = []seqStep{{raw: uncitedBlocking, hook: func() {
		// Spend is already above this cap, so the next attempt is refused.
		cap := 0.5
		if err := db.SetInitiativeBudgetCap(context.Background(), id, &cap, ""); err != nil {
			t.Error(err)
		}
	}}}
	eng, db, id = newSeqEngine(t, p)
	ctx := context.Background()
	prior, err := db.CreateRun(ctx, domain.RunModel, "", RoleOrchestrator, id, StageFraming)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRunManifest(ctx, &domain.RunManifest{RunID: prior, Usage: domain.RunUsage{CostUSD: 1},
		StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRunStatus(ctx, prior, domain.RunSucceeded, RoleOrchestrator); err != nil {
		t.Fatal(err)
	}

	outcome, obj, err := runChangeSetReview(ctx, eng, id)
	if err != nil {
		t.Fatalf("a budget refusal on the retry must not fail a review main accepted: %v", err)
	}
	if p.n() != 1 {
		t.Fatalf("calls = %d, want 1 (the retry was refused)", p.n())
	}
	findings := parse(t, obj)
	outcome.note(findings)
	if !strings.Contains(findings[0].Note, "after 1 attempt(s)") {
		t.Fatalf("note = %q", findings[0].Note)
	}
}

// Asked to cite, a reviewer that instead lowers the finding gets a note
// saying so: the severity change is recorded, not silent.
func TestDowngradeInsteadOfCitingIsNoted(t *testing.T) {
	p := &seqProvider{steps: []seqStep{{raw: uncitedBlocking}, {raw: loweredFinding}}}
	eng, _, id := newSeqEngine(t, p)

	outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatal(err)
	}
	findings := parse(t, obj)
	if findings[0].Severity != domain.SeverityMedium {
		t.Fatalf("severity = %q", findings[0].Severity)
	}
	outcome.note(findings)
	n := findings[0].Note
	if !strings.Contains(n, "raised as high, then lowered to medium") {
		t.Fatalf("note = %q, want the downgrade recorded", n)
	}
}

// A placeholder is no citation, but any real-looking path is: whether it is
// in the diff is classifyDiffEvidence's call, as it always was.
func TestPlaceholderCitationRejectedAnyPathAccepted(t *testing.T) {
	na := `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"it breaks on empty input","recommendation":"fix it","path":"n/a","requirement":"none"}]}`
	elsewhere := `{"findings":[{"severity":"high","confidence":"high","category":"x","finding":"it breaks on empty input","recommendation":"fix it","path":"pkg/other.go"}]}`
	p := &seqProvider{steps: []seqStep{{raw: na}, {raw: elsewhere}}}
	eng, _, id := newSeqEngine(t, p)

	_, obj, err := runChangeSetReview(context.Background(), eng, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.n() != 2 || str(objSlice(obj["findings"])[0]["path"]) != "pkg/other.go" {
		t.Fatalf("calls = %d, obj = %v", p.n(), obj)
	}
}

// A retry that simply omits the uncited blocker has not fixed it. The omission
// is rejected, and if no attempt brings it back the output that still carries
// the blocker is what is used, with its note.
func TestRetryThatDropsAnUncitedBlockerIsNotAccepted(t *testing.T) {
	empty := `{"findings":[]}`
	for name, steps := range map[string][]seqStep{
		"dropped on the last attempt": {{raw: uncitedBlocking}, {raw: uncitedBlocking}, {raw: empty}},
		"dropped on every retry":      {{raw: uncitedBlocking}, {raw: empty}, {raw: empty}},
	} {
		t.Run(name, func(t *testing.T) {
			p := &seqProvider{steps: steps}
			eng, _, id := newSeqEngine(t, p)
			outcome, obj, err := runChangeSetReview(context.Background(), eng, id)
			if err != nil {
				t.Fatal(err)
			}
			findings := parse(t, obj)
			if len(findings) != 1 || findings[0].Severity != domain.SeverityHigh {
				t.Fatalf("the blocker must survive: %+v", findings)
			}
			outcome.note(findings)
			if !strings.Contains(findings[0].Note, "did not cite") {
				t.Fatalf("note = %q", findings[0].Note)
			}
		})
	}
	// The retry's prompt says what was dropped.
	p := &seqProvider{steps: []seqStep{{raw: uncitedBlocking}, {raw: empty}, {raw: citedBlocking}}}
	eng, _, id := newSeqEngine(t, p)
	if _, _, err := runChangeSetReview(context.Background(), eng, id); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.calls[2].System, "is missing from your reply") {
		t.Fatalf("the third attempt is not told the finding was dropped:\n%s", p.calls[2].System)
	}
}

// When the fallback is used after a provider error, the manifest reflects the
// attempt whose output was used.
func TestFallbackKeepsItsOwnResponseForTheManifest(t *testing.T) {
	p := &seqProvider{steps: []seqStep{{raw: uncitedBlocking, model: "attempt-one-model"}, {raw: uncitedBlocking, model: "attempt-two-model"}, {err: errors.New("status 400: bad request")}}}
	eng, db, id := newSeqEngine(t, p)
	ctx := context.Background()
	runID, _, err := eng.runModel(ctx, id, StageReview, RoleAdversarialReviewer,
		ChangeSetReviewSchemaName, schema.Review, nil, "Adversarial review of change set.")
	if err != nil {
		t.Fatal(err)
	}
	m, err := db.GetRunManifest(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if m.ActualModel != "attempt-two-model" {
		t.Fatalf("manifest actual model = %q, want the model of the output actually used", m.ActualModel)
	}
}

// The change-set reviewer is shown the task code and the requirements it
// implements, so a "missing X" blocker has a code to cite.
func TestChangeSetReviewShowsCodesToCite(t *testing.T) {
	fp := scriptedProvider()
	eng, id := newGateInitiative(t, fp, config.HarnessConfig{})
	ctx := context.Background()
	if _, err := eng.Run(ctx, id, "x"); err != nil {
		t.Fatal(err)
	}
	reqs, err := eng.db.ListRequirements(ctx, id)
	if err != nil || len(reqs) == 0 {
		t.Fatalf("reqs=%v err=%v", reqs, err)
	}
	task := &domain.Task{InitiativeID: id, Title: "Implement core", Statement: "build it", Priority: domain.PriorityMust}
	if err := eng.db.CreateTask(ctx, task, reqs[0].ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := eng.db.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	ins := eng.changeSetCitationInputs(ctx, &domain.ChangeSet{InitiativeID: id, TaskID: task.ID})
	if len(ins) != 1 {
		t.Fatalf("inputs = %d, want 1", len(ins))
	}
	for _, want := range []string{got.Code, reqs[0].Code, reqs[0].Statement} {
		if !strings.Contains(ins[0].Content, want) {
			t.Errorf("citation input lacks %q:\n%s", want, ins[0].Content)
		}
	}
	if len(eng.changeSetCitationInputs(ctx, &domain.ChangeSet{InitiativeID: id})) != 0 {
		t.Error("a change set with no task must add nothing to the prompt")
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

	if _, _, err := runChangeSetReview(context.Background(), eng, id); err != nil {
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

// Empty flows (a backend or library initiative), empty components and an
// all-declined answers list are legitimate; the contract must not reject them.
func TestLegitimatelyEmptyOutputsPass(t *testing.T) {
	cases := []struct {
		role, name, schemaJSON, raw string
	}{
		{RoleProductDesigner, "product_design", schema.ProductDesign, `{"summary":"no UI","flows":[],"screens":[],"decisions":[],"risks":[]}`},
		{RoleArchitect, "architecture", schema.Architecture, `{"summary":"a script","components":[],"data_flow":[],"decisions":[],"risks":[]}`},
		{RoleProductManager, "answers", schema.Answers, `{"answers":[]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &seqProvider{steps: []seqStep{{raw: c.raw}}}
			eng, _, id := newSeqEngine(t, p)
			if _, _, err := eng.runModel(context.Background(), id, "stage", c.role, c.name, c.schemaJSON, nil, "go"); err != nil {
				t.Fatalf("a legitimately empty output was rejected: %v", err)
			}
			if p.n() != 1 {
				t.Fatalf("calls = %d, want 1", p.n())
			}
		})
	}
}

// When every attempt breaks the contract with nothing usable the step fails
// with the reason, not a silent pass, and spends exactly the existing bound.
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
		rc := roles.Must(name)
		for _, rule := range rc.Outputs {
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
			if p := contractCheck(rc, rule.Schema, obj, config.ConvergenceConfig{}).Problems(); len(p) > 0 {
				t.Errorf("demo %s output breaks the %s contract: %v", rule.Schema, name, p)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no contract declares outputs")
	}
}
