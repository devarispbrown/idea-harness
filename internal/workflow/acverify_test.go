package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/blob"
	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/review"
	"github.com/devarispbrown/idea-harness/internal/roles"
	"github.com/devarispbrown/idea-harness/internal/schema"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// newVerifyCheckFixture is an engine whose check sandbox is fake and whose only
// configured check is the acceptance criteria's own verify commands: no
// build_cmd or test_cmd, an empty workspace (so nothing is detected), and a
// requirement REQ-1 carrying acs, implemented by one task. out answers each
// command run in the sandbox.
func newVerifyCheckFixture(t *testing.T, acs []domain.AcceptanceCriterion, out func(cmd string) (string, int)) (*Engine, *store.DB, string, *domain.Requirement, *fakeCheckSandbox) {
	t.Helper()
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3},
		Check: config.CheckConfig{Image: "alpine:3.20"},
	})
	eng.SetWorkRoot(t.TempDir())
	eng.SetWorkspaceRoot(t.TempDir())
	sb := &fakeCheckSandbox{out: out}
	eng.checkSandbox = func(string) sandboxRunner { return sb }
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	req := &domain.Requirement{
		InitiativeID: ini.ID, Statement: "Deliver the thing", Priority: domain.PriorityMust,
		Status: domain.RequirementApproved, AcceptanceCriteria: acs,
	}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{InitiativeID: ini.ID, Title: "Deliver", Statement: "build it", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, req.ID, nil); err != nil {
		t.Fatal(err)
	}
	return eng, db, ini.ID, req, sb
}

// goPass is a `go test -json` stream in which TestParse passed.
const goPass = "{\"Action\":\"run\",\"Package\":\"p\",\"Test\":\"TestParse\"}\n" +
	"{\"Action\":\"pass\",\"Package\":\"p\",\"Test\":\"TestParse\"}\n" +
	"{\"Action\":\"pass\",\"Package\":\"p\"}\n"

// passingSandbox answers a go test command with a stream in which a test
// passed, and every other command with exit 0.
func passingSandbox(cmd string) (string, int) {
	if strings.HasPrefix(cmd, "go test") {
		return goPass, 0
	}
	return "", 0
}

// ranCommands lists every command the fake sandbox was asked to run.
func (f *fakeCheckSandbox) ranCommands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, o := range f.opts {
		out = append(out, o.Cmd[len(o.Cmd)-1])
	}
	return out
}

func evidenceByKey(t *testing.T, db *store.DB, reqID string) map[string]domain.VerificationEvidence {
	t.Helper()
	evs, err := db.ListEvidenceByRequirement(context.Background(), reqID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]domain.VerificationEvidence{}
	for _, e := range evs {
		out[e.CriterionKey] = e
	}
	return out
}

// TestACVerifyCommandRequested: the three role contracts ask for a verify
// command (run from the repo root in a no-network sandbox, exit 0 passes) or a
// manual marker with a reason, the PRD schema carries the fields, and a
// criterion with neither is reported as not_machine_checkable without blocking
// anything.
func TestACVerifyCommandRequested(t *testing.T) {
	for _, name := range []string{"product_manager", "engineering_lead", "verification_engineer"} {
		rc, err := roles.Load(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := strings.ToLower(strings.Join(append(append([]string{}, rc.Behaviors...), rc.Rubrics...), "\n"))
		exit := "exit 0"
		if name == "engineering_lead" {
			exit = "exits 0"
		}
		for _, want := range []string{"verify", "no network", exit} {
			if !strings.Contains(text, want) {
				t.Errorf("role %s never says %q to the model", name, want)
			}
		}
		if name != "engineering_lead" && !strings.Contains(text, "manual") {
			t.Errorf("role %s never offers verify_kind manual", name)
		}
	}
	if pm, _ := roles.Load("product_manager"); !strings.Contains(strings.Join(pm.Behaviors, "\n"), "manual_reason") {
		t.Error("product_manager never asks for a manual_reason")
	}

	var prd struct {
		Properties map[string]struct {
			Items struct {
				Properties map[string]struct {
					Items struct {
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"items"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema.PRD), &prd); err != nil {
		t.Fatal(err)
	}
	props := prd.Properties["requirements"].Items.Properties["acceptance_criteria"].Items.Properties
	for _, f := range []string{"verify", "verify_kind", "manual_reason"} {
		if _, ok := props[f]; !ok {
			t.Errorf("the PRD schema has no acceptance_criteria.%s", f)
		}
	}

	reqs := []domain.Requirement{{
		ID: "r1", Code: "REQ-1", Statement: "s",
		AcceptanceCriteria: []domain.AcceptanceCriterion{
			{Metric: "a", Target: "1", Condition: "c", Verify: "test -f hello.txt", VerifyKind: domain.VerifyCommand},
			{Metric: "b", Target: "1", Condition: "c", VerifyKind: domain.VerifyManual, ManualReason: "needs a browser"},
			{Metric: "c", Target: "1", Condition: "c"},
			{Metric: "d", Target: "1", Condition: "c", ManualReason: "needs a human"},
		},
	}, {
		ID: "r2", Code: "REQ-2", Statement: "s",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{Metric: "e", Target: "1", Condition: "c", Verify: "true"}},
	}}
	got := review.VerifyChecks("i1", reqs)
	if len(got) != 1 {
		t.Fatalf("want one finding (REQ-1's third criterion only), got %+v", got)
	}
	f := got[0]
	if f.Category != "not_machine_checkable" || !f.Advisory || f.TargetID != "r1" || !strings.Contains(f.Evidence, "#3 c 1") {
		t.Fatalf("finding = %+v", f)
	}
	if strings.Contains(f.Evidence, "#1 ") || strings.Contains(f.Evidence, "#2 ") || strings.Contains(f.Evidence, "#4 ") {
		t.Fatalf("a criterion with a command or a manual marker was flagged: %q", f.Evidence)
	}
	if blocked, why := review.EvaluateApproval(got); blocked {
		t.Fatalf("an advisory not_machine_checkable finding must not block approval: %s", why)
	}
}

// TestVerifyBlocksBeforeApply: a failing verify command is a blocking
// `acceptance` finding that carries the criterion key, the command, the exit
// code and a redacted tail of the output. The change set is rejected like a
// failing tests check: it never reaches approved, nothing is written to the
// workspace, and the command ran in the sandbox with no network and no /repo.
func TestVerifyBlocksBeforeApply(t *testing.T) {
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("line-%02d", i))
	}
	output := strings.Join(lines, "\n") + "\ntest: hello.txt: No such file\n"
	eng, db, iniID, req, sb := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "file", Target: "1", Condition: "exists", Verify: "test -f hello.txt", VerifyKind: domain.VerifyCommand},
	}, func(cmd string) (string, int) {
		if cmd == "test -f hello.txt" {
			return output, 1
		}
		return "", 0
	})
	ctx := context.Background()
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Status != domain.ChangeSetRejected {
		t.Fatalf("a failing verify must reject the change set, got %s", cs.Status)
	}
	fs := findingsOfCategory(t, db, cs.ID, "acceptance")
	if len(fs) != 1 {
		t.Fatalf("want one acceptance finding, got %+v", fs)
	}
	f := fs[0]
	if !f.Severity.Blocking() || f.Advisory || !strings.Contains(f.Finding, "FAIL") {
		t.Fatalf("not blocking: %+v", f)
	}
	for _, want := range []string{domain.CriterionKey(req.ID, 0), "test -f hello.txt", "exit code 1", "No such file", checkNoProjectMount} {
		if !strings.Contains(f.Evidence, want) {
			t.Errorf("evidence lacks %q:\n%s", want, f.Evidence)
		}
	}
	// The last 20 lines of the output: line-12..line-30 and the final one.
	if strings.Contains(f.Evidence, "line-11") || !strings.Contains(f.Evidence, "line-12") {
		t.Errorf("evidence is not the output's last %d lines:\n%s", verifyTailLines, f.Evidence)
	}

	// Nothing was written or committed, and no evidence was recorded.
	if entries, _ := os.ReadDir(eng.workspaceRoot); len(entries) != 0 {
		t.Fatalf("the rejected change set wrote to the workspace: %v", entries)
	}
	if evs := evidenceByKey(t, db, req.ID); len(evs) != 0 {
		t.Fatalf("a rejected change set recorded evidence: %+v", evs)
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err == nil {
		t.Fatal("a rejected change set must not be approvable")
	}
	if err := eng.ApplyChangeSet(ctx, iniID, cs.ID); err == nil {
		t.Fatal("a rejected change set must not be applicable")
	}
	if _, err := os.Stat(filepath.Join(eng.workspaceRoot, "hello.txt")); err == nil {
		t.Fatal("hello.txt reached the workspace")
	}

	// The same sandbox as build and tests: no network, no /repo.
	ran := false
	sb.mu.Lock()
	for _, o := range sb.opts {
		if o.Cmd[len(o.Cmd)-1] == "test -f hello.txt" {
			ran = true
			if o.Network || o.RepoRoot != "" {
				t.Fatalf("verify ran with network=%v repo=%q; want none", o.Network, o.RepoRoot)
			}
		}
	}
	sb.mu.Unlock()
	if !ran {
		t.Fatal("the verify command never ran in the sandbox")
	}
}

// TestVerifyOutputIsSweptAndRedacted: a credential a verify command prints
// rejects the change set as secret_sweep, like one printed by a tests check,
// and the stored finding never carries the value.
func TestVerifyOutputIsSweptAndRedacted(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	eng, db, iniID, _, _ := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "m", Target: "1", Condition: "c", Verify: "env | head", VerifyKind: domain.VerifyCommand},
	}, func(cmd string) (string, int) { return "GITHUB_TOKEN=" + secret + "\n", 0 })
	cs, err := eng.Execute(context.Background(), iniID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Status != domain.ChangeSetRejected {
		t.Fatalf("a credential in verify output must reject the change set, got %s", cs.Status)
	}
	if len(findingsOfCategory(t, db, cs.ID, "secret_sweep")) == 0 {
		t.Fatal("no secret_sweep finding for the credential in the verify output")
	}
	all, _ := db.ListFindingsByTarget(context.Background(), "change_set", cs.ID)
	for _, f := range all {
		if strings.Contains(f.Evidence+f.Finding+f.Note, secret) {
			t.Fatalf("a finding carries the credential: %+v", f)
		}
	}
}

// TestAutomatedEvidenceRunsVerify: a criterion whose verify command passed in
// the check phase gets `pass` evidence on apply, VerifiedBy "autopilot", with
// the command, exit code and output tail in the Note. A criterion with no
// command, or marked manual, stays needs_manual.
func TestAutomatedEvidenceRunsVerify(t *testing.T) {
	eng, db, iniID, req, sb := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "file", Target: "1", Condition: "exists", Verify: "test -f hello.txt", VerifyKind: domain.VerifyCommand},
		{Metric: "ui", Target: "1", Condition: "looks right", VerifyKind: domain.VerifyManual, ManualReason: "needs a browser"},
		{Metric: "docs", Target: "1", Condition: "read well"},
	}, func(cmd string) (string, int) { return "found hello.txt\n", 0 })
	ctx := context.Background()

	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Status != domain.ChangeSetReviewRequired {
		t.Fatalf("a passing verify must not block: %s", cs.Status)
	}
	if got := sb.ranCommands(); len(got) != 1 || got[0] != "test -f hello.txt" {
		t.Fatalf("only the one command criterion should run, ran %v", got)
	}
	passing := findingsOfCategory(t, db, cs.ID, "acceptance")
	if len(passing) != 1 || passing[0].Severity.Blocking() || !strings.Contains(passing[0].Finding, "pass") {
		t.Fatalf("want one passing observation, got %+v", passing)
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := eng.ApplyChangeSet(ctx, iniID, cs.ID); err != nil {
		t.Fatal(err)
	}

	evs := evidenceByKey(t, db, req.ID)
	pass := evs[domain.CriterionKey(req.ID, 0)]
	if pass.Status != domain.VerificationPass || pass.VerifiedBy != "autopilot" {
		t.Fatalf("criterion 0 = %+v, want pass by autopilot", pass)
	}
	if want := "test -f hello.txt → exit 0: found hello.txt"; pass.Note != want {
		t.Fatalf("note = %q, want %q", pass.Note, want)
	}
	for _, i := range []int{1, 2} {
		if got := evs[domain.CriterionKey(req.ID, i)]; got.Status != domain.VerificationNeedsManual {
			t.Fatalf("criterion %d = %+v, want needs_manual", i, got)
		}
	}
	covs, err := eng.Coverage(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if len(covs) != 1 || covs[0].Pass != 1 || covs[0].Total != 3 || covs[0].NeedsManual != 2 {
		t.Fatalf("coverage = %+v, want 1 of 3 passed", covs)
	}
}

// TestVerifyMachineEvidence: a requirement is verified when every criterion has
// pass evidence, whether a machine or a human wrote it. needs_manual is never
// promoted on its own.
func TestVerifyMachineEvidence(t *testing.T) {
	eng, db, iniID := newVerifyFixture(t)
	ctx := context.Background()
	req := &domain.Requirement{
		InitiativeID: iniID, Statement: "Two things", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{
			{Metric: "a", Target: "1", Condition: "c", Verify: "true", VerifyKind: domain.VerifyCommand},
			{Metric: "b", Target: "1", Condition: "c", VerifyKind: domain.VerifyManual, ManualReason: "human"},
		},
	}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	write := func(i int, status domain.VerificationStatus, by string) {
		t.Helper()
		if err := db.CreateVerificationEvidence(ctx, &domain.VerificationEvidence{
			InitiativeID: iniID, RequirementID: req.ID, CriterionKey: domain.CriterionKey(req.ID, i),
			Kind: domain.VerificationAcceptance, Status: status, VerifiedBy: by,
		}); err != nil {
			t.Fatal(err)
		}
	}
	status := func() domain.RequirementStatus {
		t.Helper()
		if err := eng.VerifyInitiative(ctx, iniID); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetRequirementByRef(ctx, iniID, req.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status
	}

	write(0, domain.VerificationPass, "autopilot")
	write(1, domain.VerificationNeedsManual, "verification_engineer")
	if got := status(); got == domain.RequirementVerified {
		t.Fatal("machine pass on one criterion and needs_manual on the other must not verify the requirement")
	}
	// Only a pass on the manual criterion completes it, and a human's counts.
	write(1, domain.VerificationPass, "human")
	if got := status(); got != domain.RequirementVerified {
		t.Fatalf("every criterion has pass evidence (machine and human); status = %s", got)
	}

	// All-machine evidence verifies without a human.
	req2 := &domain.Requirement{
		InitiativeID: iniID, Statement: "One thing", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{{Metric: "a", Target: "1", Condition: "c", Verify: "true"}},
	}
	if err := db.CreateRequirement(ctx, req2); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateVerificationEvidence(ctx, &domain.VerificationEvidence{
		InitiativeID: iniID, RequirementID: req2.ID, CriterionKey: domain.CriterionKey(req2.ID, 0),
		Kind: domain.VerificationAcceptance, Status: domain.VerificationPass, VerifiedBy: "autopilot",
	}); err != nil {
		t.Fatal(err)
	}
	if err := eng.VerifyInitiative(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetRequirementByRef(ctx, iniID, req2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.RequirementVerified {
		t.Fatalf("a requirement whose only criterion has machine pass evidence = %s, want verified", got.Status)
	}
}

// TestVerifyFreezeRunsFrozenCommand: plan approval records each verify command
// and a digest of them all. A requirement whose verify text is edited afterwards
// is still checked by the frozen command, with an advisory finding naming both.
func TestVerifyFreezeRunsFrozenCommand(t *testing.T) {
	eng, db, iniID, req, sb := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "file", Target: "1", Condition: "exists", Verify: "test -f hello.txt", VerifyKind: domain.VerifyCommand},
	}, func(cmd string) (string, int) { return "", 0 })
	ctx := context.Background()
	if _, err := eng.ApprovePlan(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	frozen, recorded, err := eng.frozenVerifyCommands(ctx, iniID)
	if err != nil || !recorded {
		t.Fatalf("plan approval recorded nothing: %v", err)
	}
	key := domain.CriterionKey(req.ID, 0)
	if frozen[key].Command != "test -f hello.txt" {
		t.Fatalf("frozen = %+v", frozen)
	}
	var rec verifyFreezeRecord
	if _, ok, err := eng.getRecord(ctx, verifyFreezeAggregate, iniID, verifyFreezeEvent, &rec); err != nil || !ok {
		t.Fatalf("no freeze record: %v", err)
	}
	if rec.Digest == "" || rec.Digest != verifyDigest(rec.Commands) {
		t.Fatalf("digest %q does not match the commands", rec.Digest)
	}

	// The implementer-side edit: the requirement now says something easier.
	edited, err := db.GetRequirementByRef(ctx, iniID, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	edited.AcceptanceCriteria[0].Verify = "true"
	if err := db.UpdateRequirement(ctx, edited); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if got := sb.ranCommands(); len(got) != 1 || got[0] != "test -f hello.txt" {
		t.Fatalf("the frozen command must run, not the edited one: ran %v", got)
	}
	var advisory *domain.Finding
	for _, f := range findingsOfCategory(t, db, cs.ID, "acceptance") {
		if f.Advisory {
			f := f
			advisory = &f
		}
	}
	if advisory == nil || !strings.Contains(advisory.Evidence, "frozen: test -f hello.txt") || !strings.Contains(advisory.Evidence, "current: true") {
		t.Fatalf("want an advisory naming the frozen and current commands, got %+v", advisory)
	}
	if cs.Status != domain.ChangeSetReviewRequired {
		t.Fatalf("an advisory must not block: %s", cs.Status)
	}
}

// verifyTamperCase is one change set shape against one verify command.
type verifyTamperCase struct {
	name    string
	verify  string
	setup   map[string]string // files in the workspace before the change set
	changes func(t *testing.T, eng *Engine, post string) []domain.FileChange
	want    string // "" means no tamper finding
	idea    string // the initiative's idea, when the case needs one
}

func writeWorkspaceFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func deleted(t *testing.T, eng *Engine, rel, base string) domain.FileChange {
	t.Helper()
	writeWorkspaceFile(t, eng.workspaceRoot, rel, base)
	return domain.FileChange{Path: rel, BaseDigest: blob.Digest([]byte(base)), ChangeType: domain.FileDeleted}
}

// TestVerifyTamper: a change set that deletes or skips a test a verify command
// references, or edits a script, Makefile target or package.json script it runs,
// gets one blocking `acceptance` finding. The same files left alone, or the same
// edits to files no verify command reaches, get none.
func TestVerifyTamper(t *testing.T) {
	const makefile = "check: build\n\tgo test ./p/...\n\nbuild:\n\tgo build ./...\n\nother:\n\techo hi\n"
	const pkg = "{\n  \"scripts\": {\"test\": \"vitest run\", \"lint\": \"eslint .\"}\n}\n"
	skipped := strings.Replace(parseTestBase, "\tif Parse", "\tt.Skip(\"flaky\")\n\tif Parse", 1)

	cases := []verifyTamperCase{
		{name: "deleted referenced Go test", verify: "go test ./p/...",
			changes: func(t *testing.T, eng *Engine, _ string) []domain.FileChange {
				return []domain.FileChange{deleted(t, eng, "p/parse_test.go", parseTestBase)}
			}, want: "p/parse_test.go: test file deleted"},
		{name: "deleted referenced JS test via script", verify: "pnpm test",
			setup: map[string]string{"package.json": "{\"scripts\":{\"test\":\"vitest run src/\"}}"},
			changes: func(t *testing.T, eng *Engine, _ string) []domain.FileChange {
				return []domain.FileChange{deleted(t, eng, "src/a.test.ts", "it('a', () => {})\n")}
			}, want: "src/a.test.ts: test file deleted"},
		{name: "skip added to referenced test", verify: "go test ./p -run TestParse",
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "p/parse_test.go", parseTestBase, skipped)}
			}, want: "test_skip"},
		{name: "focus added to referenced JS test", verify: "npx vitest run tests/a.test.ts",
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "tests/a.test.ts", "it('a', () => {})\n", "it.only('a', () => {})\n")}
			}, want: "test_focus"},
		{name: "edited script the command runs", verify: "sh scripts/verify.sh",
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "scripts/verify.sh", "go test ./...\n", "exit 0\n")}
			}, want: "scripts/verify.sh: script the verify command runs edited"},
		{name: "edited Makefile target named in the command", verify: "make check",
			setup: map[string]string{"Makefile": makefile},
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "Makefile", makefile, strings.Replace(makefile, "\tgo test ./p/...", "\ttrue", 1))}
			}, want: `make target "check" changed`},
		{name: "edited package.json script named in the command", verify: "npm run lint",
			setup: map[string]string{"package.json": pkg},
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "package.json", pkg, strings.Replace(pkg, "eslint .", "true", 1))}
			}, want: `package.json script "lint" changed`},

		// Not tampering.
		{name: "deleted test no command reaches", verify: "go test ./p/...",
			changes: func(t *testing.T, eng *Engine, _ string) []domain.FileChange {
				return []domain.FileChange{deleted(t, eng, "q/other_test.go", parseTestBase)}
			}},
		{name: "skip in a test no command reaches", verify: "go test ./p/...",
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "q/other_test.go", parseTestBase, skipped)}
			}},
		{name: "referenced test edited without a skip", verify: "go test ./p/...",
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "p/parse_test.go", parseTestBase, strings.Replace(parseTestBase, "\"x\"", "\"y\"", 1))}
			}},
		{name: "Makefile edit to another target", verify: "make check",
			setup: map[string]string{"Makefile": makefile},
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "Makefile", makefile, strings.Replace(makefile, "echo hi", "echo bye", 1))}
			}},
		{name: "package.json edit to another script", verify: "npm run lint",
			setup: map[string]string{"package.json": pkg},
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				return []domain.FileChange{seedBase(t, eng, post, "package.json", pkg, strings.Replace(pkg, "vitest run", "vitest", 1))}
			}},
		{name: "new script the command runs", verify: "sh scripts/verify.sh",
			changes: func(t *testing.T, eng *Engine, post string) []domain.FileChange {
				writeWorkspaceFile(t, post, "scripts/verify.sh", "exit 0\n")
				return []domain.FileChange{{Path: "scripts/verify.sh", Digest: blob.Digest([]byte("exit 0\n")), ChangeType: domain.FileAdded}}
			}},
	}
	runVerifyTamperCases(t, cases)
}

func runVerifyTamperCases(t *testing.T, cases []verifyTamperCase) {
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, db, iniID, _, _ := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
				{Metric: "m", Target: "1", Condition: "c", Verify: tc.verify, VerifyKind: domain.VerifyCommand},
			}, passingSandbox)
			for rel, content := range tc.setup {
				writeWorkspaceFile(t, eng.workspaceRoot, rel, content)
			}
			ctx := context.Background()
			if tc.idea != "" {
				if _, err := db.SQL().Exec(`UPDATE initiatives SET description = ? WHERE id = ?`, tc.idea, iniID); err != nil {
					t.Fatal(err)
				}
			}
			cs, err := eng.Execute(ctx, iniID)
			if err != nil {
				t.Fatal(err)
			}
			if got := findingsOfCategory(t, db, cs.ID, "acceptance"); len(got) != 1 {
				t.Fatalf("Execute alone should leave only the pass observation, got %+v", got)
			}
			post := t.TempDir()
			files := tc.changes(t, eng, post)
			if err := eng.recordVerifyTamperFindings(ctx, &cs, files, postReader(post), eng.testRawBase); err != nil {
				t.Fatal(err)
			}
			var tamper []domain.Finding
			for _, f := range findingsOfCategory(t, db, cs.ID, "acceptance") {
				if strings.Contains(f.Finding, "deletes, skips or edits") {
					tamper = append(tamper, f)
				}
			}
			if tc.want == "" {
				if len(tamper) != 0 {
					t.Fatalf("no tamper expected, got %+v", tamper)
				}
				return
			}
			if len(tamper) != 1 {
				t.Fatalf("want one tamper finding, got %+v", tamper)
			}
			f := tamper[0]
			if !f.Severity.Blocking() || f.Advisory || f.Code != "" {
				t.Fatalf("tamper must be a plain blocking finding: %+v", f)
			}
			if !strings.Contains(f.Evidence, tc.want) || !strings.Contains(f.Evidence, "verify of REQ-1 criterion 1") {
				t.Fatalf("evidence lacks %q:\n%s", tc.want, f.Evidence)
			}
		})
	}
}

// TestVerifyTamperBlocksApproval drives a real Execute: the workspace holds the
// test a verify command runs and the agent's post-image skips it. The change
// set reaches review_required but a plain approve is refused.
func TestVerifyTamperBlocksApproval(t *testing.T) {
	eng, db, iniID, _, _ := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "m", Target: "1", Condition: "c", Verify: "go test ./p/...", VerifyKind: domain.VerifyCommand},
	}, passingSandbox)
	writeWorkspaceFile(t, eng.workspaceRoot, "p/parse_test.go", parseTestBase)
	// The placeholder replaces the file: TestParse is gone from the post-image.
	eng.testExtraFiles = []string{"p/parse_test.go"}
	ctx := context.Background()
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	var tamper int
	for _, f := range findingsOfCategory(t, db, cs.ID, "acceptance") {
		if strings.Contains(f.Finding, "deletes, skips or edits") {
			tamper++
		}
	}
	if tamper != 1 {
		t.Fatalf("want one tamper finding, got %d", tamper)
	}
	err = eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved")
	if err == nil || !strings.Contains(err.Error(), "review_open_blocking") {
		t.Fatalf("a plain approve must be denied with review_open_blocking, got %v", err)
	}
}

// TestVerifyWithoutAnImageIsNotRunOnTheHost: with no check.image and no
// toolchain to derive one from, nothing runs the verify command: not the
// sandbox, and never the host. The change set is not rejected for it (the
// project may simply have no toolchain, like the demo's), an advisory says so,
// and the criterion stays needs_manual.
func TestVerifyWithoutAnImageIsNotRunOnTheHost(t *testing.T) {
	eng, db, iniID, req, sb := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "file", Target: "1", Condition: "exists", Verify: "test -f hello.txt", VerifyKind: domain.VerifyCommand},
	}, func(string) (string, int) { return "", 0 })
	eng.cfg.Check.Image = ""
	ctx := context.Background()
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Status != domain.ChangeSetReviewRequired {
		t.Fatalf("a missing image must not reject the change set: %s", cs.Status)
	}
	if got := sb.ranCommands(); len(got) != 0 {
		t.Fatalf("nothing should have run, ran %v", got)
	}
	fs := findingsOfCategory(t, db, cs.ID, "acceptance")
	if len(fs) != 1 || !fs[0].Advisory || !strings.Contains(fs[0].Finding, "not run") {
		t.Fatalf("want one advisory saying the verify was not run, got %+v", fs)
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := eng.ApplyChangeSet(ctx, iniID, cs.ID); err != nil {
		t.Fatal(err)
	}
	got := evidenceByKey(t, db, req.ID)[domain.CriterionKey(req.ID, 0)]
	if got.Status != domain.VerificationNeedsManual {
		t.Fatalf("an unrun verify must leave the criterion needs_manual, got %+v", got)
	}
	const want = "verify skipped: no toolchain detected; set check.image"
	if got.Note != want {
		t.Fatalf("evidence note = %q, want %q", got.Note, want)
	}

	// The reason reaches every place the criterion surfaces as "needs you".
	reqs, err := eng.reportRequirements(ctx, iniID)
	if err != nil || len(reqs) != 1 || len(reqs[0].Criteria) != 1 {
		t.Fatalf("report requirements = %+v, %v", reqs, err)
	}
	if c := reqs[0].Criteria[0]; c.Status != "needs_you" || c.ManualReason != want {
		t.Fatalf("report criterion = %+v, want needs_you with reason %q", c, want)
	}
	rep, err := eng.AutopilotReport(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ManualCriteria) != 1 || rep.ManualCriteria[0].ManualReason != want {
		t.Fatalf("manual criteria = %+v, want reason %q", rep.ManualCriteria, want)
	}
	items, err := eng.Inbox(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		if it.Kind == "manual_criterion" && strings.Contains(it.Detail, want) && strings.Contains(it.Title, want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no inbox manual_criterion item carries %q: %+v", want, items)
	}
}

// TestVerifySkipNoteNamesAmbiguousToolchains: two toolchains are not a missing
// one, and the note says which were found.
func TestVerifySkipNoteNamesAmbiguousToolchains(t *testing.T) {
	eng, _, iniID, _, _ := newVerifyCheckFixture(t, []domain.AcceptanceCriterion{
		{Metric: "file", Target: "1", Condition: "exists", Verify: "test -f x", VerifyKind: domain.VerifyCommand},
	}, func(string) (string, int) { return "", 0 })
	eng.cfg.Check.Image = ""
	root := eng.rootFor(iniID)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := eng.verifySkipNote(iniID); got != "" {
		t.Fatalf("go.mod alone derives an image; skip note = %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, ".nvmrc"), []byte("22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := eng.verifySkipNote(iniID)
	if !strings.HasPrefix(got, "verify skipped: ambiguous toolchain") || !strings.HasSuffix(got, "; set check.image") {
		t.Fatalf("skip note = %q", got)
	}
	eng.cfg.Check.Image = "alpine:3"
	if got := eng.verifySkipNote(iniID); got != "" {
		t.Fatalf("a configured image means nothing is skipped; note = %q", got)
	}
}
