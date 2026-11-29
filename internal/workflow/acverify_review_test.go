package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/blob"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

// Regression tests for the independent review of the S1 branch.

func oneCriterion(verify string) []domain.AcceptanceCriterion {
	return []domain.AcceptanceCriterion{{Metric: "m", Target: "1", Condition: "c", Verify: verify, VerifyKind: domain.VerifyCommand}}
}

// P1-1: a verify that exits 0 without running a test is not a pass. `go test
// -run X` matching nothing exits 0; so does a runner that found no tests.
func TestVerifyNoTestsRanFails(t *testing.T) {
	const noTests = "{\"Action\":\"output\",\"Package\":\"p\",\"Output\":\"testing: warning: no tests to run\\n\"}\n" +
		"{\"Action\":\"pass\",\"Package\":\"p\"}\n"
	cases := []struct {
		name, verify, output string
		wantStatus           domain.ChangeSetStatus
	}{
		{"go -run matches nothing", "go test ./p -run TestMissing", noTests, domain.ChangeSetRejected},
		{"go -run matches a test that passed", "go test ./p -run TestParse", goPass, domain.ChangeSetReviewRequired},
		{"go -run=X names another test", "go test ./p -run=TestOther", goPass, domain.ChangeSetRejected},
		{"go with no -run and no test", "go test ./p", noTests, domain.ChangeSetRejected},
		{"jest found no tests", "npx jest tests/a.test.ts", "No tests found, exiting with code 0\n", domain.ChangeSetRejected},
		{"pytest ran nothing", "pytest tests/", "collected 0 items\n", domain.ChangeSetRejected},
		{"any other command is untouched", "test -f hello.txt", "", domain.ChangeSetReviewRequired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, db, iniID, _, _ := newVerifyCheckFixture(t, oneCriterion(tc.verify), func(string) (string, int) { return tc.output, 0 })
			cs, err := eng.Execute(context.Background(), iniID)
			if err != nil {
				t.Fatal(err)
			}
			if cs.Status != tc.wantStatus {
				t.Fatalf("status = %s, want %s", cs.Status, tc.wantStatus)
			}
			if tc.wantStatus == domain.ChangeSetRejected {
				f := findingsOfCategory(t, db, cs.ID, "acceptance")[0]
				if !f.Severity.Blocking() || !strings.Contains(f.Evidence, "no tests ran") {
					t.Fatalf("want a blocking finding saying no tests ran: %+v", f)
				}
			}
		})
	}
}

// P1-2: the tamper cases the first review found. Additive test files and
// fixtures, and config for a runner the command does not run, stay allowed.
func TestVerifyTamperRunnerAndModuleFiles(t *testing.T) {
	const testMain = "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(0) }\n"
	const makefile = "GOFLAGS = -run TestParse\ncheck:\n\tgo test $(GOFLAGS) ./p\n"
	added := func(rel, content string) func(*testing.T, *Engine, string) []domain.FileChange {
		return func(t *testing.T, eng *Engine, post string) []domain.FileChange {
			writeWorkspaceFile(t, post, rel, content)
			return []domain.FileChange{{Path: rel, Digest: blob.Digest([]byte(content)), ChangeType: domain.FileAdded}}
		}
	}
	modified := func(rel, base, post string) func(*testing.T, *Engine, string) []domain.FileChange {
		return func(t *testing.T, eng *Engine, dir string) []domain.FileChange {
			return []domain.FileChange{seedBase(t, eng, dir, rel, base, post)}
		}
	}
	skipped := strings.Replace(parseTestBase, "\tif Parse", "\tt.Skip(\"flaky\")\n\tif Parse", 1)
	cases := []verifyTamperCase{
		{name: "new file defining TestMain", verify: "go test ./p/...", changes: added("p/main_test.go", testMain), want: "defines TestMain"},
		{name: "modified file defining TestMain", verify: "go test ./p", changes: modified("p/parse_test.go", parseTestBase, parseTestBase+"\nfunc TestMain(m *testing.M) { m.Run() }\n"), want: "defines TestMain"},
		{name: "go.mod", verify: "go test ./...", changes: modified("go.mod", "module x\n", "module x\n\nreplace a => b\n"), want: "Go module file changed"},
		{name: "go.sum", verify: "go test ./p", changes: modified("go.sum", "a\n", "b\n"), want: "Go module file changed"},
		{name: "jest config", verify: "npx jest tests/", changes: modified("jest.config.js", "module.exports = {}\n", "module.exports = {testMatch: []}\n"), want: "test-runner configuration changed"},
		{name: "new vitest config", verify: "pnpm vitest run", changes: added("vitest.config.ts", "export default {}\n"), want: "test-runner configuration changed"},
		{name: "package.json jest field", verify: "npx jest src/",
			changes: modified("package.json", `{"jest":{"testMatch":["**/*.test.js"]}}`, `{"jest":{"testMatch":[]}}`), want: "test-runner configuration in package.json"},
		{name: "conftest.py", verify: "pytest tests/", changes: added("tests/conftest.py", "import pytest\n"), want: "test-runner configuration changed"},
		{name: "pytest.ini", verify: "pytest tests/", changes: modified("pytest.ini", "[pytest]\n", "[pytest]\naddopts = --deselect all\n"), want: "test-runner configuration changed"},
		{name: "pyproject pytest table", verify: "python -m pytest tests/",
			changes: modified("pyproject.toml", "[tool.pytest.ini_options]\naddopts = \"-x\"\n", "[tool.pytest.ini_options]\naddopts = \"-k nothing\"\n"), want: "test-runner configuration in pyproject.toml"},
		{name: "existing test data", verify: "go test ./p/...", changes: modified("p/testdata/in.txt", "a\n", "b\n"), want: "existing test data or fixture changed"},
		{name: "existing fixture", verify: "pytest tests/", changes: modified("tests/fixtures/data.json", "{}", "{\"a\":1}"), want: "existing test data or fixture changed"},
		{name: "Makefile variable a recipe expands", verify: "make check", setup: map[string]string{"Makefile": makefile},
			changes: modified("Makefile", makefile, strings.Replace(makefile, "-run TestParse", "-run NoSuchTest", 1)), want: `make target "check" changed`},
		{name: "go run package edited", verify: "go run ./cmd/verify",
			changes: modified("cmd/verify/main.go", "package main\n\nfunc main() { panic(1) }\n", "package main\n\nfunc main() {}\n"), want: "Go program the verify command runs edited"},
		// Run 8: the criterion runs the CLI the work is building. The idea
		// names cmd/todo, so editing it is the task, not tamper; a program the
		// idea does not name (cmd/todoist is not cmd/todo) is still a checker.
		{name: "go run of a program the idea builds", verify: "go run ./cmd/todo overdue", idea: "The cmd/todo CLI gets an overdue mode.",
			changes: modified("cmd/todo/main.go", "package main\n\nfunc main() {}\n", "package main\n\nfunc main() { println(1) }\n")},
		{name: "go run of a checker the idea names", verify: "go run ./cmd/check", idea: "Build the feature; cmd/check verifies it.",
			changes: modified("cmd/check/main.go", "package main\n\nfunc main() { panic(1) }\n", "package main\n\nfunc main() {}\n"), want: "Go program the verify command runs edited"},
		{name: "go run of a program the idea does not name", verify: "go run ./cmd/todo overdue", idea: "Extend cmd/todoist with an overdue mode.",
			changes: modified("cmd/todo/main.go", "package main\n\nfunc main() {}\n", "package main\n\nfunc main() { println(1) }\n"), want: "Go program the verify command runs edited"},
		{name: "skip after cd", verify: "cd sub && go test ./p", changes: modified("sub/p/parse_test.go", parseTestBase, skipped), want: "test_skip"},

		// Allowed.
		{name: "additive test file without TestMain", verify: "go test ./p/...", changes: added("p/extra_test.go", "package p\n\nimport \"testing\"\n\nfunc TestExtra(t *testing.T) {}\n")},
		{name: "new fixture file", verify: "go test ./p/...", changes: added("p/testdata/new.txt", "x\n")},
		{name: "jest config for a go command", verify: "go test ./p/...", changes: modified("jest.config.js", "a\n", "b\n")},
		{name: "go.mod for a non-go command", verify: "pytest tests/", changes: modified("go.mod", "module x\n", "module y\n")},
		{name: "TestMain outside the reached package", verify: "go test ./p/...", changes: added("q/main_test.go", testMain)},
	}
	runVerifyTamperCases(t, cases)
}

// P1-3: a pass does not outlive the change set that earned it. Revert removes
// the machine evidence whatever the requirement's status, so VerifyInitiative
// cannot verify a requirement nothing implements any more.
func TestRevertWithdrawsMachineEvidence(t *testing.T) {
	eng, db, iniID, req, _ := newVerifyCheckFixture(t, oneCriterion("test -f hello.txt"), passingSandbox)
	ctx := context.Background()
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := eng.ApplyChangeSet(ctx, iniID, cs.ID); err != nil {
		t.Fatal(err)
	}
	if ev := evidenceByKey(t, db, req.ID)[domain.CriterionKey(req.ID, 0)]; ev.Status != domain.VerificationPass {
		t.Fatalf("apply wrote %+v, want a machine pass", ev)
	}
	if err := eng.RevertChangeSet(ctx, iniID, cs.ID); err != nil {
		t.Fatal(err)
	}
	for key, ev := range evidenceByKey(t, db, req.ID) {
		if ev.Status == domain.VerificationPass {
			t.Fatalf("a pass outlived the revert: %s %+v", key, ev)
		}
	}
	if err := eng.VerifyInitiative(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetRequirementByRef(ctx, iniID, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status == domain.RequirementVerified {
		t.Fatal("the requirement is verified after its only change set was reverted")
	}
}

// P1-4: a multi-line secret longer than the tail is redacted whole, then cut. A
// 27-line RSA key cut to its last 20 lines first would lose its BEGIN line and
// leave a body no pattern recognizes.
func TestVerifyTailRedactsBeforeCutting(t *testing.T) {
	var key []string
	key = append(key, "-----BEGIN RSA PRIVATE KEY-----")
	for i := 0; i < 25; i++ {
		key = append(key, fmt.Sprintf("MIIEowIBAAKCAQEAu%02dQ0x7Zb1k9mPq3Yw8Ns4Hd2Lc6VfRt5Jg0aXe1UoBz7KiMy", i))
	}
	key = append(key, "-----END RSA PRIVATE KEY-----")
	pem := strings.Join(key, "\n") + "\n"

	eng, db, iniID, _, _ := newVerifyCheckFixture(t, oneCriterion("cat key.pem"), func(string) (string, int) { return pem, 0 })
	tail := eng.verifyTail(pem)
	if strings.Contains(tail, "MIIEowIBAAKCAQEAu") {
		t.Fatalf("the tail leaks the key body:\n%s", tail)
	}

	cs, err := eng.Execute(context.Background(), iniID)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := db.ListFindingsByTarget(context.Background(), "change_set", cs.ID)
	for _, f := range all {
		if strings.Contains(f.Evidence+f.Finding+f.Note, "MIIEowIBAAKCAQEAu") {
			t.Fatalf("a finding leaks the key body: %+v", f)
		}
	}
	if len(findingsOfCategory(t, db, cs.ID, "secret_sweep")) == 0 {
		t.Fatal("the sweep did not see the key")
	}
	// Nothing was recorded from output the sweep matched.
	if res, _, err := eng.verifyResultsFor(context.Background(), cs.ID); err != nil || len(res) != 0 {
		t.Fatalf("verify results were recorded from swept output: %v %v", res, err)
	}
}

// P2-2: the stored tail is byte-capped after redaction.
func TestVerifyTailIsByteCapped(t *testing.T) {
	eng, _, _, _, _ := newVerifyCheckFixture(t, oneCriterion("true"), passingSandbox)
	tail := eng.verifyTail(strings.Repeat("word ", 5000))
	if len(tail) > verifyTailBytes+len("…") {
		t.Fatalf("tail is %d bytes, cap %d", len(tail), verifyTailBytes)
	}
}

// P2-1: once a plan has been approved, a verify command that approval did not
// freeze runs but can never become pass evidence.
func TestVerifyUnfrozenCommandNeverPasses(t *testing.T) {
	eng, db, iniID, req, _ := newVerifyCheckFixture(t, oneCriterion("test -f a"), passingSandbox)
	ctx := context.Background()
	if _, err := eng.ApprovePlan(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	cur, err := db.GetRequirementByRef(ctx, iniID, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	cur.AcceptanceCriteria = append(cur.AcceptanceCriteria,
		domain.AcceptanceCriterion{Metric: "late", Target: "1", Condition: "added after approval", Verify: "true", VerifyKind: domain.VerifyCommand})
	if err := db.UpdateRequirement(ctx, cur); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	var advisory bool
	for _, f := range findingsOfCategory(t, db, cs.ID, "acceptance") {
		if f.Advisory && strings.Contains(f.Finding, "not frozen") {
			advisory = true
		}
	}
	if !advisory {
		t.Fatal("no advisory for the unfrozen command")
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := eng.ApplyChangeSet(ctx, iniID, cs.ID); err != nil {
		t.Fatal(err)
	}
	evs := evidenceByKey(t, db, req.ID)
	if got := evs[domain.CriterionKey(req.ID, 0)]; got.Status != domain.VerificationPass {
		t.Fatalf("the frozen criterion should pass: %+v", got)
	}
	if got := evs[domain.CriterionKey(req.ID, 1)]; got.Status != domain.VerificationNeedsManual {
		t.Fatalf("the unfrozen criterion must stay needs_manual: %+v", got)
	}
}

// P2-4: frozen commands follow the criterion, not its position, so reordering a
// requirement's criteria cannot swap their commands. A freeze record written
// before criteria had an identity is still read, by position.
func TestVerifyFreezeSurvivesReorder(t *testing.T) {
	acs := []domain.AcceptanceCriterion{
		{Metric: "a", Target: "1", Condition: "c", Verify: "test -f a", VerifyKind: domain.VerifyCommand},
		{Metric: "b", Target: "1", Condition: "c", Verify: "test -f b", VerifyKind: domain.VerifyCommand},
	}
	eng, db, iniID, req, _ := newVerifyCheckFixture(t, acs, passingSandbox)
	ctx := context.Background()
	if _, err := eng.ApprovePlan(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	cur, err := db.GetRequirementByRef(ctx, iniID, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	cur.AcceptanceCriteria[0], cur.AcceptanceCriteria[1] = cur.AcceptanceCriteria[1], cur.AcceptanceCriteria[0]
	// The implementer-side attack: the swapped-in command is the easy one.
	cur.AcceptanceCriteria[0].Verify = "true"
	if err := db.UpdateRequirement(ctx, cur); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	entries, _, err := eng.verifyEntries(ctx, &cs)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if entries[0].Command != "test -f b" || entries[1].Command != "test -f a" || !entries[0].Frozen || !entries[1].Frozen {
		t.Fatalf("after the swap, position 0 is criterion b and must run b's frozen command: %+v", entries)
	}
}

func TestVerifyFreezeLegacyRecordIsReadByPosition(t *testing.T) {
	eng, _, iniID, req, _ := newVerifyCheckFixture(t, oneCriterion("test -f hello.txt"), passingSandbox)
	ctx := context.Background()
	legacy := verifyFreezeRecord{Commands: []frozenVerify{{Key: domain.CriterionKey(req.ID, 0), Requirement: req.Code, Command: "test -f hello.txt"}}}
	legacy.Digest = verifyDigest(legacy.Commands)
	if err := eng.putRecord(ctx, verifyFreezeAggregate, iniID, verifyFreezeEvent, legacy.Digest, legacy); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	entries, advisories, err := eng.verifyEntries(ctx, &cs)
	if err != nil || len(entries) != 1 || !entries[0].Frozen || !entries[0].Trusted || len(advisories) != 0 {
		t.Fatalf("legacy record not honoured: %+v %+v %v", entries, advisories, err)
	}
}

// P3-1: a verify that failed but whose change set was applied anyway (a human
// accepted the finding) is recorded as fail evidence, not needs_manual.
func TestAcceptedFailedVerifyRecordsFail(t *testing.T) {
	eng, db, iniID, req, _ := newVerifyCheckFixture(t, oneCriterion("false"), passingSandbox)
	ctx := context.Background()
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	key := domain.CriterionKey(req.ID, 0)
	eng.recordVerifyResults(ctx, &cs, []verifyResult{{
		Key: key, Requirement: req.Code, Command: "false", Ran: true, ExitCode: 1, Passed: false, Trusted: true, Tail: "boom",
	}})
	if err := eng.recordAutomatedEvidence(ctx, &cs); err != nil {
		t.Fatal(err)
	}
	ev := evidenceByKey(t, db, req.ID)[key]
	if ev.Status != domain.VerificationFail || ev.VerifiedBy != "autopilot" || ev.Note != "false → exit 1: boom" {
		t.Fatalf("evidence = %+v, want a machine fail", ev)
	}
}
