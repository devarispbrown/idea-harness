package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/executor"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// apFix is an autopilot run over the fake model, a fake check sandbox and a
// scripted agent: the harness's own pipeline, with the agent and the build
// and test results under the test's control. The repository is real, so the
// release worktree and the merge are the real thing.
type apFix struct {
	t         *testing.T
	eng       *Engine
	db        *store.DB
	fp        *model.FakeProvider
	iniID     string
	workspace string

	mu       sync.Mutex
	cur      string
	attempts map[string]int
	briefs   map[string][]string

	// tests, build answer "did it pass" for a task's nth agent run.
	tests func(title string, n int) bool
	build func(title string, n int) bool
	// agent may add files to a run's work root, after the placeholder executor
	// has written its own.
	agent func(title string, n int, workRoot string)

	tasks map[string]*domain.Task

	// alias makes the placeholder agent write what another task's run wrote
	// (it names its file after the task title), so a task whose work is already
	// in the release comes back as a NoOp change set.
	alias map[string]string
	// critFail makes the fake sandbox fail a criterion's verify command for
	// the named task title.
	critFail func(title string) bool
}

type apExec struct {
	executor.Executor
	fix *apFix
}

func (x *apExec) Start(ctx context.Context, req executor.Request) (executor.Attempt, error) {
	x.fix.mu.Lock()
	x.fix.attempts[req.TaskTitle]++
	n := x.fix.attempts[req.TaskTitle]
	x.fix.cur = req.TaskTitle
	x.fix.briefs[req.TaskTitle] = append(x.fix.briefs[req.TaskTitle], req.Brief)
	x.fix.mu.Unlock()
	if a, ok := x.fix.alias[req.TaskTitle]; ok {
		req.TaskTitle = a
	}
	att, err := x.Executor.Start(ctx, req)
	if err == nil && x.fix.agent != nil {
		x.fix.agent(req.TaskTitle, n, req.WorkRoot)
	}
	return att, err
}

// sandboxAnswer is what the fake check sandbox prints for a command.
func (f *apFix) sandboxAnswer(failTests string) func(string) (string, int) {
	return func(cmd string) (string, int) {
		f.mu.Lock()
		title, n := f.cur, f.attempts[f.cur]
		f.mu.Unlock()
		switch {
		case strings.HasPrefix(cmd, "tsc"):
			if f.build != nil && !f.build(title, n) {
				return "src/a.ts(1,1): error TS2304: Cannot find name 'x'.", 1
			}
			return "", 0
		case strings.HasPrefix(cmd, "go test"):
			if f.tests != nil && !f.tests(title, n) {
				return failTests, 1
			}
			return goPass, 0
		case strings.Contains(cmd, "<(") || strings.HasPrefix(cmd, "check-syntax"):
			// What dash prints for a command it cannot parse.
			return `sh: 1: Syntax error: "(" unexpected`, 2
		case strings.HasPrefix(cmd, "[["):
			return "sh: 1: [[: not found", 127
		case strings.HasPrefix(cmd, "check-nested"):
			// A test that ran the implementer's broken script: sh's words, but
			// the verify command itself ran.
			return "--- FAIL: TestScript\nsh: 1: Syntax error: \"(\" unexpected\nFAIL", 1
		case strings.HasPrefix(cmd, "check-crit"):
			if f.critFail != nil && f.critFail(title) {
				return "criterion failed", 1
			}
		}
		return "", 0
	}
}

// newAPFix is an initiative at plan_approved with the given tasks (title ->
// the titles it depends on), all implementing one requirement whose only
// criterion needs a person.
func newAPFix(t *testing.T, ap config.AutopilotConfig, titles []string, deps map[string][]string) *apFix {
	t.Helper()
	return newAPFixCriteria(t, ap, titles, deps, []domain.AcceptanceCriterion{{Metric: "look", Target: "right", Condition: "to a person",
		VerifyKind: domain.VerifyManual, ManualReason: "needs a person"}})
}

// newAPFixCriteria is newAPFix with the requirement's acceptance criteria given.
func newAPFixCriteria(t *testing.T, ap config.AutopilotConfig, titles []string, deps map[string][]string, acs []domain.AcceptanceCriterion) *apFix {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	ap.Enabled = true
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3},
		Check:    config.CheckConfig{Image: "alpine:3.20"},
		BuildCmd: "tsc --noEmit", TestCmd: "go test ./...",
		Autopilot: ap,
	})
	eng.SetWorkRoot(t.TempDir())
	workspace := t.TempDir()
	gitOutTest(t, workspace, "init", "-q", "-b", "main")
	gitOutTest(t, workspace, "config", "user.name", "t")
	gitOutTest(t, workspace, "config", "user.email", "t@t")
	if err := os.WriteFile(filepath.Join(workspace, "seed.txt"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutTest(t, workspace, "add", "seed.txt")
	gitOutTest(t, workspace, "commit", "-q", "-m", "seed")
	eng.SetWorkspaceRoot(workspace)

	f := &apFix{t: t, eng: eng, db: db, fp: fp, workspace: workspace,
		attempts: map[string]int{}, briefs: map[string][]string{}, tasks: map[string]*domain.Task{}}
	failTests := checkoutFixture(t, "go-json.txt")
	eng.checkSandbox = func(string) sandboxRunner { return &fakeCheckSandbox{out: f.sandboxAnswer(failTests)} }
	eng.testWrapExecutor = func(ex executor.Executor) executor.Executor { return &apExec{Executor: ex, fix: f} }

	ctx := context.Background()
	ini := &domain.Initiative{Title: "CSV export", Description: "CSV export"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	f.iniID = ini.ID
	req := &domain.Requirement{
		InitiativeID: ini.ID, Statement: "Export invoices", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: acs,
	}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, title := range titles {
		var depIDs []string
		for _, d := range deps[title] {
			depIDs = append(depIDs, f.tasks[d].ID)
		}
		task := &domain.Task{InitiativeID: ini.ID, Title: title, Statement: "build " + title, Priority: domain.PriorityMust}
		if err := db.CreateTask(ctx, task, req.ID, depIDs); err != nil {
			t.Fatal(err)
		}
		f.tasks[title] = task
	}
	if err := db.SetInitiativeStatus(ctx, ini.ID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	apReviewBackoff = 0
	return f
}

func (f *apFix) drive() *DriveResult {
	f.t.Helper()
	res, err := f.eng.DriveAutopilot(context.Background(), f.iniID)
	if err != nil {
		f.t.Fatalf("DriveAutopilot: %v", err)
	}
	return res
}

func (f *apFix) csFor(title string) []domain.ChangeSet {
	f.t.Helper()
	sets, err := f.db.ListChangeSetsByTask(context.Background(), f.tasks[title].ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return sets
}

func (f *apFix) report() *AutopilotReport {
	f.t.Helper()
	rep, err := f.eng.AutopilotReport(context.Background(), f.iniID)
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

// humanTransitions counts the events a human wrote anywhere in the database.
func humanTransitions(t *testing.T, db *store.DB) int {
	t.Helper()
	var n int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE actor = ?`, store.HumanActor).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func eventActors(t *testing.T, db *store.DB, aggregate, operation string) []string {
	t.Helper()
	rows, err := db.SQL().Query(`SELECT actor FROM events WHERE aggregate_type = ? AND operation = ? ORDER BY seq`, aggregate, operation)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// hollowReviewAt is a blocking verify_hollow review naming path.
func hollowReviewAt(path, category, finding string) string {
	return strings.ReplaceAll(blockingReview(category, finding), "hello.txt", path)
}

func blockingReview(category, finding string) string {
	return `{"findings":[{"severity":"high","confidence":"high","category":"` + category + `","finding":"` + finding +
		`","evidence":"hello.txt","impact":"wrong","recommendation":"fix it","path":"hello.txt","in_diff":true}]}`
}

// TestAutopilotGate is AC-5: with autopilot on, a clean change set goes
// review_required -> approved -> applied as "autopilot", the PRD and the plan
// that passed their review are approved as "autopilot" with the verify freeze
// recorded, and with autopilot off nothing changes.
func TestAutopilotGate(t *testing.T) {
	ctx := context.Background()

	t.Run("a clean change set is approved and applied by autopilot", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		cs, err := f.eng.Execute(ctx, f.iniID)
		if err != nil {
			t.Fatal(err)
		}
		if cs.Status != domain.ChangeSetApplied {
			t.Fatalf("status = %s, want applied", cs.Status)
		}
		if got := eventActors(t, f.db, "change_set", "review_required->approved"); len(got) != 1 || got[0] != store.ActorAutopilot {
			t.Fatalf("approval actors = %v, want [autopilot]", got)
		}
		if n := humanTransitions(t, f.db); n != 0 {
			t.Fatalf("%d events by a human", n)
		}
		if cs.GitCommitSHA == "" {
			t.Fatalf("applied in the release worktree but not committed: %q", cs.GitCommitWarning)
		}
	})

	t.Run("with autopilot off nothing changes", func(t *testing.T) {
		eng, db := newTestEngine(t, model.NewFakeProvider(), config.HarnessConfig{Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}})
		eng.SetWorkRoot(t.TempDir())
		eng.SetWorkspaceRoot(t.TempDir())
		ini := &domain.Initiative{Title: "x", Description: "x"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateTask(ctx, &domain.Task{InitiativeID: ini.ID, Title: "t", Statement: "s", Priority: domain.PriorityMust}, "", nil); err != nil {
			t.Fatal(err)
		}
		cs, err := eng.Execute(ctx, ini.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cs.Status != domain.ChangeSetReviewRequired {
			t.Fatalf("status = %s, want review_required (a human decides)", cs.Status)
		}
		if got := eventActors(t, db, "change_set", "review_required->approved"); len(got) != 0 {
			t.Fatalf("something approved it: %v", got)
		}
		if act, err := eng.NextAction(ctx, ini.ID); err != nil || act != "advance" && act != "wait" && !strings.HasPrefix(act, "review ") {
			t.Fatalf("NextAction = %q, %v", act, err)
		}
	})

	t.Run("the PRD and the plan are approved by autopilot and the verify freeze is recorded", func(t *testing.T) {
		eng, db := newTestEngine(t, model.NewFakeProvider(), config.HarnessConfig{
			Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}, Autopilot: config.AutopilotConfig{Enabled: true},
		})
		ini := &domain.Initiative{Title: "x", Description: "x"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		if status, err := eng.Run(ctx, ini.ID, "x"); err != nil || status != domain.InitiativeApproved {
			t.Fatalf("Run = %s, %v", status, err)
		}
		if status, err := eng.Advance(ctx, ini.ID); err != nil || status != domain.InitiativePlanApproved {
			t.Fatalf("Advance = %s, %v", status, err)
		}
		for _, op := range []string{"approved", "plan_approved"} {
			got := eventActors(t, db, "initiative", op)
			if len(got) != 1 || got[0] != store.ActorAutopilot {
				t.Fatalf("%s actors = %v, want [autopilot]", op, got)
			}
		}
		if _, ok, err := eng.frozenVerifyCommands(ctx, ini.ID); err != nil || !ok {
			t.Fatalf("no verify freeze was recorded on automatic plan approval (ok=%v, err=%v)", ok, err)
		}
		if n := humanTransitions(t, db); n != 0 {
			t.Fatalf("%d events by a human", n)
		}
	})

	t.Run("prd_gate and plan_gate bring back a stop", func(t *testing.T) {
		eng, db := newTestEngine(t, model.NewFakeProvider(), config.HarnessConfig{
			Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3},
			Autopilot: config.AutopilotConfig{Enabled: true, PRDGate: true, PlanGate: true},
		})
		ini := &domain.Initiative{Title: "x", Description: "x"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		status, err := eng.Run(ctx, ini.ID, "x")
		got, _ := db.GetInitiative(ctx, ini.ID)
		// The gate's own reason, not prd_review/plan_review: those mean a review
		// that did not converge, and every surface said so for a PRD or plan that
		// had passed (check 2026-12-01).
		if err != nil || status != domain.InitiativeNeedsHumanJudgment || got.JudgmentReason != domain.JudgmentPRDGate {
			t.Fatalf("Run = %s (%s), %v; want the PRD held at prd_gate", status, got.JudgmentReason, err)
		}
		gateStop(t, eng, ini.ID, "resolve prd-gate", "approval:PRD", "/approve")
		// An open [NEEDS CLARIFICATION] question makes the daemon refuse the
		// approve, so the item says what comes first and offers no button.
		q := &domain.Question{InitiativeID: ini.ID, Question: "Which region?", Status: domain.QuestionOpen, NeedsClarification: true}
		if err := db.CreateQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
		if items, _ := eng.Inbox(ctx, ini.ID); !slices.ContainsFunc(items, func(it InboxItem) bool {
			return it.Kind == "approval" && len(it.Actions) == 0 && strings.Contains(it.Detail, "NEEDS CLARIFICATION")
		}) {
			t.Fatalf("inbox = %+v; want the approval item without an action while a clarification is open", items)
		}
		// prd_gate keeps decisions for the person; answering one marks the
		// requirement citing it stale, and approving signs that off (run 18).
		reqs, _ := db.ListRequirements(ctx, ini.ID)
		if len(reqs) == 0 {
			t.Fatal("no requirements")
		}
		dec := &domain.Decision{InitiativeID: ini.ID, Code: "DEC-9", Type: domain.DecisionType("design"),
			Question: "q", Options: []string{"a", "b"}, Recommendation: "a", Status: domain.DecisionOpen}
		if err := db.CreateDecision(ctx, dec); err != nil {
			t.Fatal(err)
		}
		if err := db.WireRequirementDerivedFromDecision(ctx, ini.ID, reqs[0].ID, dec.ID); err != nil {
			t.Fatal(err)
		}
		if err := db.ResolveDecision(ctx, dec.ID, "a", store.HumanActor); err != nil {
			t.Fatal(err)
		}
		// A mark the person's answers did not make (here, a decision another
		// actor decided) is not theirs to sign off by approving: it stays.
		other := &domain.Decision{InitiativeID: ini.ID, Code: "DEC-8", Type: domain.DecisionType("design"),
			Question: "q2", Options: []string{"a", "b"}, Recommendation: "a", Status: domain.DecisionOpen}
		if err := db.CreateDecision(ctx, other); err != nil {
			t.Fatal(err)
		}
		if err := db.WireRequirementDerivedFromDecision(ctx, ini.ID, reqs[0].ID, other.ID); err != nil {
			t.Fatal(err)
		}
		if err := db.ResolveDecision(ctx, other.ID, "a", store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		if items, _ := eng.Inbox(ctx, ini.ID); !slices.ContainsFunc(items, func(it InboxItem) bool {
			return it.Kind == "approval" && strings.Contains(it.Detail, "approving also acknowledges the 1 item(s)")
		}) {
			t.Fatalf("inbox = %+v; want the approval item to say approving acknowledges the stale mark", items)
		}
		if err := eng.Approve(ctx, ini.ID); err != nil {
			t.Fatal(err)
		}
		if st, _ := db.ListStaleItems(ctx, ini.ID); len(st) != 1 || st[0].DecisionID != other.ID {
			t.Fatalf("active stale marks after approving at prd_gate = %+v, want only the one DEC-8 made", st)
		}
		status, err = eng.Advance(ctx, ini.ID)
		got, _ = db.GetInitiative(ctx, ini.ID)
		if err != nil || status != domain.InitiativeNeedsHumanJudgment || got.JudgmentReason != domain.JudgmentPlanGate {
			t.Fatalf("Advance = %s (%s), %v; want the plan held at plan_gate", status, got.JudgmentReason, err)
		}
		gateStop(t, eng, ini.ID, "resolve plan-gate", "approval:PLAN", "/approve-plan")
		// The driver parks on the gate; it does not regenerate a plan that passed
		// its review (it did once, before parking, a wasted model call).
		res, err := eng.DriveAutopilot(ctx, ini.ID)
		if err != nil || res == nil || res.Outcome != DriveParked || !strings.Contains(res.Why, "plan_gate") {
			t.Fatalf("DriveAutopilot = %+v, %v; want parked on the plan gate", res, err)
		}
		if st, _ := eng.apState(ctx, ini.ID); st.Replans != 0 {
			t.Fatalf("%d re-plans at the plan gate; want 0", st.Replans)
		}
	})
}

// TestAutopilotNeverOverridesDeny is AC-6: a change set autopilot may not
// approve is not approved, and what it is not approved for decides what
// happens to it. A credential, an escape from the workspace, a command on the
// host and a corrupt blob park the task on the spot; a suppression, a verify
// tamper and a protected path go back to the agent, never past it; a plan
// defect and a cap stop the run.
func TestAutopilotNeverOverridesDeny(t *testing.T) {
	ctx := context.Background()

	// finding is a change set with one finding on it, reviewed and waiting.
	withFinding := func(t *testing.T, f domain.Finding) (*apFix, *domain.ChangeSet) {
		fix := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		cs := &domain.ChangeSet{InitiativeID: fix.iniID, TaskID: fix.tasks["Implement core"].ID, PatchDigest: "d", Status: domain.ChangeSetDraft}
		if err := fix.db.CreateChangeSet(ctx, cs); err != nil {
			t.Fatal(err)
		}
		for _, to := range []domain.ChangeSetStatus{domain.ChangeSetChecksRunning, domain.ChangeSetReviewRequired} {
			if err := fix.db.TransitionChangeSet(ctx, cs.ID, map[domain.ChangeSetStatus]domain.ChangeSetStatus{
				domain.ChangeSetChecksRunning: domain.ChangeSetDraft, domain.ChangeSetReviewRequired: domain.ChangeSetChecksRunning}[to], to, "t"); err != nil {
				t.Fatal(err)
			}
		}
		if err := fix.db.SetChangeSetReview(ctx, cs.ID, "run", "t"); err != nil {
			t.Fatal(err)
		}
		f.InitiativeID, f.TargetType, f.TargetID = fix.iniID, "change_set", cs.ID
		if f.Confidence == "" {
			f.Confidence = domain.ConfidenceHigh
		}
		if err := fix.db.CreateFinding(ctx, &f); err != nil {
			t.Fatal(err)
		}
		got, err := fix.db.GetChangeSet(ctx, cs.ID)
		if err != nil {
			t.Fatal(err)
		}
		return fix, got
	}

	t.Run("a change set with no findings is clean", func(t *testing.T) {
		fix, cs := withFinding(t, domain.Finding{Severity: domain.SeverityObservation, Category: "build", Finding: "build passes — pass"})
		if ok, park, why := fix.eng.CanAutoApprove(ctx, cs); !ok || park != "" {
			t.Fatalf("CanAutoApprove = %v, %q, %q; want clean", ok, park, why)
		}
	})

	for _, code := range []domain.DenyCode{domain.DenyCodeSecretSweep, domain.DenyCodePathEscape, domain.DenyCodeHostExec, domain.DenyCodeBlobDigestMismatch} {
		t.Run("hard stop "+string(code), func(t *testing.T) {
			fix, cs := withFinding(t, domain.Finding{
				Severity: domain.SeverityHigh, Category: "denied", Code: code, Finding: string(code) + " in the change set",
				Disposition: domain.DispositionRejected,
			})
			ok, park, why := fix.eng.CanAutoApprove(ctx, cs)
			if ok || park != domain.JudgmentHardStop || !strings.Contains(why, string(code)) {
				t.Fatalf("CanAutoApprove = %v, %q, %q; want a hard stop naming %s", ok, park, why, code)
			}
			// Settling it parks the task at once: no second round.
			if err := fix.eng.apSettleOne(ctx, fix.iniID, *fix.tasks["Implement core"], cs.ID); err != nil {
				t.Fatal(err)
			}
			rep := fix.report()
			if len(rep.Parked) != 1 || rep.Parked[0].Reason != domain.JudgmentHardStop {
				t.Fatalf("parked = %+v, want one hard_stop", rep.Parked)
			}
			if after, _ := fix.db.GetChangeSet(ctx, cs.ID); after.Status == domain.ChangeSetApproved || after.Status == domain.ChangeSetApplied {
				t.Fatalf("a hard stop was approved: %s", after.Status)
			}
		})
	}

	t.Run("a credential finding is a hard stop whatever its code", func(t *testing.T) {
		fix, cs := withFinding(t, domain.Finding{
			Severity: domain.SeverityCritical, Category: "secret_sweep", Finding: "x.go:3: looks like an AWS access key", SecretFingerprint: "fp",
		})
		if ok, park, _ := fix.eng.CanAutoApprove(ctx, cs); ok || park != domain.JudgmentHardStop {
			t.Fatalf("CanAutoApprove = %v, %q", ok, park)
		}
	})

	for name, f := range map[string]domain.Finding{
		"a suppression":             {Severity: domain.SeverityHigh, Category: "suppression", Finding: "skips a test"},
		"a verify tamper":           {Severity: domain.SeverityHigh, Category: "acceptance", Finding: "deletes the test a verify command runs"},
		"a protected path":          {Severity: domain.SeverityHigh, Category: "protected_path", Finding: "edits .github/workflows/ci.yml"},
		"a blocking review finding": {Severity: domain.SeverityHigh, Category: "correctness", Finding: "off by one"},
	} {
		t.Run(name+" is never approved, and goes back to the agent", func(t *testing.T) {
			fix, cs := withFinding(t, f)
			ok, park, why := fix.eng.CanAutoApprove(ctx, cs)
			if ok || park != "" || why == "" {
				t.Fatalf("CanAutoApprove = %v, %q, %q; want not clean and not a hard stop", ok, park, why)
			}
			if approved, err := fix.eng.autopilotGate(ctx, cs.ID); err != nil || approved {
				t.Fatalf("autopilotGate = %v, %v; it approved past a finding", approved, err)
			}
			if after, _ := fix.db.GetChangeSet(ctx, cs.ID); after.Status != domain.ChangeSetReviewRequired {
				t.Fatalf("status = %s, want review_required", after.Status)
			}
		})
	}

	t.Run("a human's accepted finding does not hold a change set", func(t *testing.T) {
		fix, cs := withFinding(t, domain.Finding{Severity: domain.SeverityHigh, Category: "suppression", Finding: "removes a test with its feature",
			Disposition: domain.DispositionAcceptedRisk, DispositionActor: store.HumanActor})
		if ok, _, why := fix.eng.CanAutoApprove(ctx, cs); !ok {
			t.Fatalf("CanAutoApprove = false (%s); a human accepted it", why)
		}
	})

	t.Run("a credential in the change set parks the task in the first round", func(t *testing.T) {
		fix := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		fix.agent = func(_ string, _ int, root string) {
			_ = os.WriteFile(filepath.Join(root, "config.txt"), []byte("aws_access_key_id = AKIAIOSFODNN7EXAMPLE\naws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\n"), 0o644)
		}
		res := fix.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		if n := fix.attempts["Implement core"]; n != 1 {
			t.Fatalf("the agent ran %d times; a hard stop gets no fix round", n)
		}
		rep := fix.report()
		if len(rep.Parked) != 1 || rep.Parked[0].Reason != domain.JudgmentHardStop || !strings.Contains(rep.Parked[0].Why, "secret_sweep") {
			t.Fatalf("parked = %+v", rep.Parked)
		}
		if _, err := os.Stat(filepath.Join(fix.eng.rootFor(fix.iniID), "config.txt")); err == nil {
			t.Fatal("the credential reached the release worktree")
		}
	})

	t.Run("a command that would run on the host parks the task", func(t *testing.T) {
		fix := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		cfg := fix.eng.snapshotConfig().cfg
		cfg.Check.Image = "" // no sandbox image: the checks refuse to run on the host
		fix.eng.Reload(cfg, fix.eng.snapshotConfig().registry, nil, fix.eng.snapshotConfig().blobs, nil)
		res := fix.drive()
		rep := fix.report()
		if res.Outcome != DriveParked || len(rep.Parked) != 1 || rep.Parked[0].Reason != domain.JudgmentHardStop || !strings.Contains(rep.Parked[0].Why, "host_exec") {
			t.Fatalf("outcome %s, parked %+v", res.Outcome, rep.Parked)
		}
		if fix.attempts["Implement core"] != 1 {
			t.Fatalf("the agent ran %d times", fix.attempts["Implement core"])
		}
	})

	t.Run("a cap stops the run: rounds, minutes and the dollar budget", func(t *testing.T) {
		// Rounds: one round allowed in all, and the first task uses it.
		fix := newAPFix(t, config.AutopilotConfig{MaxRoundsPerRelease: 1}, []string{"A", "B"}, nil)
		res := fix.drive()
		if res.Outcome != DriveParked || res.Reason != domain.JudgmentCapHit {
			t.Fatalf("rounds: outcome %s, reason %q (%s)", res.Outcome, res.Reason, res.Why)
		}
		if fix.attempts["B"] != 0 {
			t.Fatal("a second task started after the round cap")
		}
		ini, _ := fix.db.GetInitiative(ctx, fix.iniID)
		if ini.Status != domain.InitiativeNeedsHumanJudgment || ini.JudgmentReason != domain.JudgmentCapHit {
			t.Fatalf("initiative = %s/%s", ini.Status, ini.JudgmentReason)
		}

		// Minutes: the agent runs that happened already used the whole allowance.
		fix = newAPFix(t, config.AutopilotConfig{MaxReleaseMinutes: 1}, []string{"A", "B"}, nil)
		st, _ := fix.eng.apState(ctx, fix.iniID)
		if reason, _, err := fix.eng.apCapReached(ctx, fix.iniID, st); err != nil || reason != "" {
			t.Fatalf("a fresh run is at a cap: %q, %v", reason, err)
		}
		fix.recordAgentRun(120_000)
		if reason, why, err := fix.eng.apCapReached(ctx, fix.iniID, st); err != nil || reason != domain.JudgmentCapHit || !strings.Contains(why, "max_release_minutes") {
			t.Fatalf("apCapReached = %q, %q, %v", reason, why, err)
		}
		if res := fix.drive(); res.Outcome != DriveParked || res.Reason != domain.JudgmentCapHit || fix.attempts["A"] != 0 {
			t.Fatalf("minutes: outcome %s, reason %q, A ran %d times", res.Outcome, res.Reason, fix.attempts["A"])
		}

		// Dollars: the planner's call spends past the initiative's cap, so the
		// agent is refused (the daemon parks the initiative on that error), and the
		// next time the driver runs it stops before the round, parked on the budget.
		fix = newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		fix.fp.EnqueueCost("implementation_brief", 0.60)
		if err := fix.db.SetInitiativeBudgetCap(ctx, fix.iniID, capUSD(0.50), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := fix.eng.DriveAutopilot(ctx, fix.iniID); !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("DriveAutopilot = %v, want the budget stop", err)
		}
		if fix.attempts["A"] != 0 {
			t.Fatal("the agent started past the dollar cap")
		}
		res = fix.drive()
		if res.Outcome != DriveParked || res.Reason != domain.JudgmentBudget || fix.attempts["A"] != 0 {
			t.Fatalf("dollars: outcome %s, reason %q (%s), A ran %d times", res.Outcome, res.Reason, res.Why, fix.attempts["A"])
		}
	})

	t.Run("a plan defect is re-planned once and then parks the run", func(t *testing.T) {
		fp := model.NewFakeProvider()
		// A task that implements no requirement: the plan review's deterministic
		// traceability check blocks it, every time.
		fp.SetResponse("execution_plan", `{"summary":"s","tasks":[{"title":"Orphan","statement":"x","requirement":"","priority":"must","estimate":"S","depends_on":[]}]}`)
		eng, db := newTestEngine(t, fp, config.HarnessConfig{
			Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}, Autopilot: config.AutopilotConfig{Enabled: true},
		})
		ini := &domain.Initiative{Title: "x", Description: "x"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Run(ctx, ini.ID, "x"); err != nil {
			t.Fatal(err)
		}
		res, err := eng.DriveAutopilot(ctx, ini.ID)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome != DriveParked || res.Reason != domain.JudgmentPlanReview {
			t.Fatalf("outcome %s, reason %q (%s); want the run parked at the plan", res.Outcome, res.Reason, res.Why)
		}
		st, _ := eng.apState(ctx, ini.ID)
		if st.Replans != 1 {
			t.Fatalf("replans = %d, want exactly one", st.Replans)
		}
		if sets, _ := db.ListChangeSets(ctx, ini.ID); len(sets) != 0 {
			t.Fatalf("a task of a defective plan ran: %d change sets", len(sets))
		}
		if n := humanTransitions(t, db); n != 0 {
			t.Fatalf("%d events by a human", n)
		}
	})
}

// recordAgentRun writes an agent run that lasted ms milliseconds.
func (f *apFix) recordAgentRun(ms int64) {
	f.t.Helper()
	ctx := context.Background()
	runID, err := f.db.CreateRun(ctx, domain.RunAgent, "", "implementer", f.iniID, "agent:TASK-1")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.CreateRunManifest(ctx, &domain.RunManifest{RunID: runID, Usage: domain.RunUsage{DurationMS: ms}}); err != nil {
		f.t.Fatal(err)
	}
}

// TestAutopilotFixLoop is AC-7: everything that is not clean and not a hard
// stop goes back to the same task, up to max_rounds_per_task; a round that
// fails the way the last one did, or worse, parks the task as
// fix_rounds_exhausted; independent tasks continue and dependents wait.
func TestAutopilotFixLoop(t *testing.T) {
	ctx := context.Background()

	t.Run("fail then pass in two rounds", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		f.tests = func(_ string, n int) bool { return n >= 2 }
		res := f.drive()
		if res.Outcome != DriveComplete {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		if got := f.attempts["Implement core"]; got != 2 {
			t.Fatalf("the agent ran %d times, want 2", got)
		}
		sets := f.csFor("Implement core")
		if len(sets) != 2 {
			t.Fatalf("%d change sets, want 2", len(sets))
		}
		var rejected, applied int
		for _, cs := range sets {
			switch cs.Status {
			case domain.ChangeSetRejected:
				rejected++
			case domain.ChangeSetApplied:
				applied++
			}
		}
		if rejected != 1 || applied != 1 {
			t.Fatalf("rejected %d, applied %d", rejected, applied)
		}
		// The second brief carries what failed, from the harness, not a transcript.
		briefs := f.briefs["Implement core"]
		if !strings.Contains(briefs[1], "Result of the previous attempt") || !strings.Contains(briefs[1], "tests: FAIL") {
			t.Fatalf("the second brief does not carry the failing check:\n%s", briefs[1])
		}
		if strings.Contains(briefs[0], "Result of the previous attempt") {
			t.Fatal("the first brief claims a previous attempt")
		}
		rep := f.report()
		if rep.RoundsPerTask["TASK-1"] != 2 || rep.Rounds != 2 || len(rep.Parked) != 0 {
			t.Fatalf("report = %+v", rep)
		}
		if n := humanTransitions(t, f.db); n != 0 {
			t.Fatalf("%d events by a human", n)
		}
	})

	t.Run("a blocking review finding goes back, with its code, location and recommendation in the brief", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		f.fp.EnqueueResponse("change_set_review", blockingReview("correctness", "the export drops the last row"))
		res := f.drive()
		if res.Outcome != DriveComplete {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		second := f.briefs["Implement core"][1]
		for _, want := range []string{"Open blocking findings on that attempt", "correctness (high) hello.txt:", "the export drops the last row", "Fix: fix it"} {
			if !strings.Contains(second, want) {
				t.Fatalf("the second brief is missing %q:\n%s", want, second)
			}
		}
		// A finding closed by sending the change set back no longer holds the
		// completion gate (the run completed).
		if open, err := f.eng.hasOpenBlockingFindings(ctx, f.iniID); err != nil || open {
			t.Fatalf("open blocking findings after the run: %v, %v", open, err)
		}
	})

	t.Run("a task gets one verify_hollow round; later ones are advisory and reported", func(t *testing.T) {
		// Run 8b: the reviewer raised a new verify_hollow nit every round and
		// the task used every round. The first goes back; after that they are
		// listed as hotspots and the task goes in.
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		// The agent changes the flagged file each round, as in run 8b.
		f.agent = func(_ string, n int, root string) {
			if err := os.WriteFile(filepath.Join(root, "core_test.go"), []byte(fmt.Sprintf("package core\n\nvar round = %d\n", n)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestExport asserts nothing about the row count"))
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestExport does not assert the field type"))
		res := f.drive()
		if res.Outcome != DriveComplete {
			t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
		}
		if got := f.attempts["Implement core"]; got != 2 {
			t.Fatalf("the agent ran %d times: one verify_hollow round, then the doubt is advisory", got)
		}
		hs := f.report().Hotspots
		found := false
		for _, l := range hs.WeakVerify {
			found = found || strings.Contains(l, "test may be weak") && strings.Contains(l, "field type")
		}
		if !found {
			t.Fatalf("the advisory verify_hollow is not in the report: %v", hs.WeakVerify)
		}
	})

	t.Run("a verify_hollow test the round left unchanged stays blocking and parks", func(t *testing.T) {
		// Real run 15: the agent changed nothing in its verify_hollow round,
		// the same never-failing test came back, and the one-round limit
		// merged it as verified. An unchanged flagged file keeps the finding
		// blocking, and the repeat parks the task for a person.
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		f.agent = func(_ string, _ int, root string) {
			if err := os.WriteFile(filepath.Join(root, "core_test.go"), []byte("package core // the same hollow test\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestReverse asserts got != got"))
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestReverse asserts got != got"))
		res := f.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome %s (%s): an unaddressed hollow test must not merge", res.Outcome, res.Why)
		}
		if got := f.attempts["Implement core"]; got != 2 {
			t.Fatalf("the agent ran %d times, want 2 (the fix round, then the park)", got)
		}
	})

	t.Run("a cosmetic edit to the flagged hollow test does not address it, and a reworded finding is the same finding", func(t *testing.T) {
		// Gaps after run 15c: respacing the test or adding a comment changed its
		// digest, and the reviewer's rewording made the repeat look new, so the
		// task spent a third round before parking.
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		src := []string{
			"package core\n\nfunc TestReverse(t *T) { got := 1; if got != got { t.Fatal() }; _ = []int{1} }\n",
			"package core\n\n// TestReverse checks Reverse.\nfunc TestReverse(t *T) {\n\tgot := 1\n\tif got != got {\n\t\tt.Fatal(\n\t\t)\n\t}\n\t_ = []int{\n\t\t1,\n\t}\n}\n",
		}
		f.agent = func(_ string, n int, root string) {
			if err := os.WriteFile(filepath.Join(root, "core_test.go"), []byte(src[min(n, 2)-1]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestReverse asserts got != got"))
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "The only check in TestReverse compares got with itself"))
		res := f.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome %s (%s): a respaced hollow test must not merge", res.Outcome, res.Why)
		}
		if got := f.attempts["Implement core"]; got != 2 {
			t.Fatalf("the agent ran %d times, want 2: the reworded repeat is no progress", got)
		}
	})

	t.Run("renaming the flagged hollow test does not address it", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		f.agent = func(_ string, n int, root string) {
			name := "core_test.go"
			if n > 1 {
				name = "core_renamed_test.go"
				_ = os.Remove(filepath.Join(root, "core_test.go"))
			}
			if err := os.WriteFile(filepath.Join(root, name), []byte("package core // the same hollow test\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestReverse asserts got != got"))
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_renamed_test.go", "verify_hollow", "TestReverse asserts got != got"))
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_renamed_test.go", "verify_hollow", "TestReverse asserts got != got"))
		res := f.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome %s (%s): a renamed but unchanged hollow test must not merge", res.Outcome, res.Why)
		}
	})

	t.Run("a critical verify_hollow after the round stays blocking", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		f.fp.EnqueueResponse("change_set_review", hollowReviewAt("core_test.go", "verify_hollow", "TestExport asserts nothing"))
		f.fp.EnqueueResponse("change_set_review", strings.Replace(hollowReviewAt("core_test.go", "verify_hollow", "TestExport can never fail"), `"high"`, `"critical"`, 1))
		f.agent = func(_ string, n int, root string) {
			if err := os.WriteFile(filepath.Join(root, "core_test.go"), []byte(fmt.Sprintf("package core\n\nvar round = %d\n", n)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		res := f.drive()
		// The file changed, but the finding is critical: it stays blocking, and
		// the repeat on the same test parks instead of merging.
		if res.Outcome != DriveParked {
			t.Fatalf("outcome %s (%s): a critical verify_hollow is never made advisory", res.Outcome, res.Why)
		}
	})

	t.Run("the round limit parks the task", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
		// Different each round, so none of them is "no progress": tests, build, tests.
		f.tests = func(_ string, n int) bool { return n == 2 }
		f.build = func(_ string, n int) bool { return n != 2 }
		res := f.drive()
		rep := f.report()
		if res.Outcome != DriveParked || res.Reason != domain.JudgmentFixRoundsExhausted {
			t.Fatalf("outcome %s, reason %q (%s)", res.Outcome, res.Reason, res.Why)
		}
		if got := f.attempts["Implement core"]; got != 3 {
			t.Fatalf("the agent ran %d times, want max_rounds_per_task = 3", got)
		}
		if len(rep.Parked) != 1 || !strings.Contains(rep.Parked[0].Why, "3 of 3 rounds") {
			t.Fatalf("parked = %+v", rep.Parked)
		}
		ini, _ := f.db.GetInitiative(ctx, f.iniID)
		if ini.Status != domain.InitiativeNeedsHumanJudgment || ini.JudgmentReason != domain.JudgmentFixRoundsExhausted {
			t.Fatalf("initiative = %s/%s", ini.Status, ini.JudgmentReason)
		}
		if act, _ := f.eng.NextAction(ctx, f.iniID); act != "parked" {
			t.Fatalf("NextAction = %q, want parked", act)
		}
	})

	t.Run("a round that fails as the last one did parks the task", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		f.tests = func(string, int) bool { return false }
		res := f.drive()
		rep := f.report()
		if res.Outcome != DriveParked || len(rep.Parked) != 1 || rep.Parked[0].Reason != domain.JudgmentFixRoundsExhausted {
			t.Fatalf("outcome %s, parked %+v", res.Outcome, rep.Parked)
		}
		if got := f.attempts["Implement core"]; got != 2 {
			t.Fatalf("the agent ran %d times, want 2 (limit 5, but round 2 changed nothing)", got)
		}
		// A superset is no progress either: round 2 adds a failing build.
		f = newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"Implement core"}, nil)
		f.tests = func(string, int) bool { return false }
		f.build = func(_ string, n int) bool { return n < 2 }
		f.drive()
		if got := f.attempts["Implement core"]; got != 2 {
			t.Fatalf("a superset of the last round's failures ran %d times, want 2", got)
		}
	})

	t.Run("independent tasks continue while one is parked, and its dependents wait", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A", "B", "C"}, map[string][]string{"C": {"A"}})
		f.tests = func(title string, _ int) bool { return title != "A" }
		res := f.drive()
		if res.Outcome != DriveParked || res.Reason != domain.JudgmentFixRoundsExhausted {
			t.Fatalf("outcome %s, reason %q (%s)", res.Outcome, res.Reason, res.Why)
		}
		if f.attempts["B"] != 1 || f.csFor("B")[0].Status != domain.ChangeSetApplied {
			t.Fatalf("B: %d runs, change sets %+v; the independent task must finish", f.attempts["B"], f.csFor("B"))
		}
		if f.attempts["C"] != 0 {
			t.Fatalf("C ran %d times; it depends on a parked task", f.attempts["C"])
		}
		if len(res.Parked) != 1 || res.Parked[0].Task != "TASK-1" {
			t.Fatalf("parked = %+v", res.Parked)
		}
		// A parked task holds no change set open for the others.
		for _, cs := range f.csFor("A") {
			if changeSetIsOpen(cs.Status) {
				t.Fatalf("%s is still %s", cs.HumanID, cs.Status)
			}
		}
		// The run is not complete, so nothing was merged.
		if out := gitOutTest(t, f.workspace, "log", "--oneline", "main"); strings.Contains(out, "Merge idea/") {
			t.Fatalf("a run with a parked task was merged:\n%s", out)
		}
	})

	t.Run("a parked task can be unparked and gets fresh rounds", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		f.tests = func(string, int) bool { return false }
		if res := f.drive(); res.Outcome != DriveParked {
			t.Fatalf("outcome %s", res.Outcome)
		}
		f.tests = func(string, int) bool { return true }
		if err := f.eng.UnparkAutopilotTask(ctx, f.iniID, "TASK-1"); err != nil {
			t.Fatal(err)
		}
		// The run was parked on the initiative too: it is put back to work by
		// whoever resolves it.
		if err := f.db.TransitionInitiative(ctx, f.iniID, domain.InitiativePlanApproved, store.HumanActor, domain.InitiativeNeedsHumanJudgment); err != nil {
			t.Fatal(err)
		}
		if res := f.drive(); res.Outcome != DriveComplete {
			t.Fatalf("after unparking: outcome %s (%s)", res.Outcome, res.Why)
		}
	})
}

// TestAutopilotZeroTouch is AC-26: from an idea to a merged, complete
// initiative with no transition by a human, on the fake model, with the PRD,
// the plan and each change set approved by autopilot.
func TestAutopilotZeroTouch(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"unused"}, nil)
	// A fresh initiative the demo model plans itself: the PRD has a criterion
	// with a verify command and one that needs a person.
	ini := &domain.Initiative{Title: "Recipe app", Description: "A recipe sharing app"}
	if err := f.db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	if status, err := f.eng.Run(ctx, ini.ID, ini.Description); err != nil || status != domain.InitiativeApproved {
		t.Fatalf("Run = %s, %v", status, err)
	}

	res, err := f.eng.DriveAutopilot(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
	got, _ := f.db.GetInitiative(ctx, ini.ID)
	if got.Status != domain.InitiativeComplete {
		t.Fatalf("status = %s", got.Status)
	}
	if n := humanTransitions(t, f.db); n != 0 {
		t.Fatalf("%d events by a human; a zero-touch run has none", n)
	}
	// plan_approved is also what releasing a claim after a step writes (as the
	// orchestrator), so the approval is the one by autopilot.
	for _, op := range []string{"approved", "plan_approved"} {
		found := false
		for _, a := range eventActors(t, f.db, "initiative", op) {
			found = found || a == store.ActorAutopilot
		}
		if !found {
			t.Fatalf("%s was not approved by autopilot (actors %v)", op, eventActors(t, f.db, "initiative", op))
		}
	}
	if a := eventActors(t, f.db, "change_set", "review_required->approved"); len(a) == 0 || a[0] != store.ActorAutopilot {
		t.Fatalf("change sets approved by %v, want autopilot", a)
	}
	// Merged into the branch the run started from, worktree removed.
	if out := gitOutTest(t, f.workspace, "log", "--oneline", "main"); !strings.Contains(out, "Merge idea/") {
		t.Fatalf("the release was not merged into main:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(f.workspace, "hello.txt")); err != nil {
		t.Fatalf("the merged work is not in the checkout: %v", err)
	}
	if res.Release == nil || !res.Release.Merged {
		t.Fatalf("release = %+v", res.Release)
	}
	// The report has what S4 prints.
	rep, err := f.eng.AutopilotReport(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rounds != 1 || len(rep.Commits) != 1 || rep.Commits[0].SHA == "" || len(rep.Parked) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	// The criterion that needs a person is still listed as needing one.
	cov, err := f.eng.Coverage(ctx, ini.ID)
	if err != nil || len(cov) == 0 || cov[0].NeedsManual != 1 || cov[0].Pass != 1 {
		t.Fatalf("coverage = %+v, %v", cov, err)
	}
}

// TestAutopilotResume: an interrupted run is journaled as paused and the next
// DriveAutopilot carries on from the journal: the rounds a task used and the
// task that was parked are not forgotten, and nothing is run twice.
func TestAutopilotResume(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A", "B"}, nil)
	f.tests = func(title string, n int) bool { return !(title == "A" && n == 1) }

	// The run is cancelled while the second task is about to start.
	cctx, cancel := context.WithCancel(ctx)
	f.agent = func(title string, n int, _ string) {
		if title == "B" {
			cancel()
		}
	}
	if _, err := f.eng.DriveAutopilot(cctx, f.iniID); err == nil || !errors.Is(err, context.Canceled) && cctx.Err() == nil {
		t.Fatalf("DriveAutopilot after cancel: %v", err)
	}
	// A claim left by an interrupted step is released by the daemon; here the
	// initiative is simply put back, as reconcileStaleOperations does.
	if ini, _ := f.db.GetInitiative(ctx, f.iniID); ini.Status == domain.InitiativeRunning {
		if err := f.db.ReleaseInitiativeClaim(ctx, f.iniID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
	}
	f.eng.MarkAutopilotPaused(ctx, f.iniID, "the daemon restarted")
	if st, _ := f.eng.apState(ctx, f.iniID); !st.Paused {
		t.Fatal("the run is not journaled as paused")
	}
	ranA := f.attempts["A"]
	if ranA != 2 {
		t.Fatalf("A ran %d times before the interruption, want 2 (one failed round, one that passed)", ranA)
	}

	f.agent = nil
	res := f.drive()
	if res.Outcome != DriveComplete {
		t.Fatalf("outcome after resume = %s (%s)", res.Outcome, res.Why)
	}
	if f.attempts["A"] != ranA {
		t.Fatalf("A ran again after it was applied: %d -> %d", ranA, f.attempts["A"])
	}
	st, _ := f.eng.apState(ctx, f.iniID)
	if st.Paused || st.Resumes != 1 {
		t.Fatalf("paused %v, resumes %d", st.Paused, st.Resumes)
	}
	// B was cut off mid-attempt: that attempt is not one of its rounds, so it
	// used one round, not two (it would have counted against max_rounds_per_task).
	if rep := f.report(); rep.Resumes != 1 || rep.RoundsPerTask["TASK-1"] != 2 || rep.RoundsPerTask["TASK-2"] != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if n := humanTransitions(t, f.db); n != 0 {
		t.Fatalf("%d events by a human", n)
	}
}

// gateStop checks what a prd_gate or plan_gate stop tells a person: the /next
// token, and one inbox item whose single action approves.
func gateStop(t *testing.T, eng *Engine, iniID, token, ref, suffix string) {
	t.Helper()
	ctx := context.Background()
	if act, err := eng.NextAction(ctx, iniID); err != nil || act != token {
		t.Fatalf("NextAction = %q, %v; want %q", act, err, token)
	}
	items, err := eng.Inbox(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	var found *InboxItem
	for i := range items {
		if items[i].ID == iniID+":"+ref {
			found = &items[i]
		}
	}
	if found == nil || found.Kind != "approval" || len(found.Actions) != 1 || !strings.HasSuffix(found.Actions[0].Path, suffix) {
		t.Fatalf("inbox = %+v; want one approval item %s whose action ends %s", items, ref, suffix)
	}
}
