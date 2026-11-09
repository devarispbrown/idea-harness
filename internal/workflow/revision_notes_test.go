package workflow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/executor"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/security"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// planState is what a revision must not disturb when it changes nothing: how
// many versions the execution plan has, and the codes its tasks carry.
func planState(t *testing.T, eng *Engine, iniID string) (versions int, latest int, codes []string) {
	t.Helper()
	ctx := context.Background()
	arts, err := eng.db.ListArtifacts(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	families := map[string]bool{}
	for _, a := range arts {
		if a.Kind == domain.ArtifactExecutionPlan {
			versions++
			families[a.ArtifactID] = true
			if a.Version > latest {
				latest = a.Version
			}
		}
	}
	if len(families) > 1 {
		t.Fatalf("the execution plan has %d artifact families; a revision must add a version, not a family", len(families))
	}
	tasks, err := eng.db.ListTasks(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks {
		codes = append(codes, tk.Code)
	}
	sort.Strings(codes)
	return versions, latest, codes
}

// TestARevisionThatChangesNothingKeepsTheVersionAndTaskCodes pins the plan
// half of the "Ask for a revision" defect: a revision whose regenerated plan
// was identical produced "Execution plan v1" a second time (a new artifact
// family, so the UI offered "Diff v1 → v1") and renumbered TASK-1 to TASK-2,
// because every task was deleted and recreated through a monotonic counter.
func TestARevisionThatChangesNothingKeepsTheVersionAndTaskCodes(t *testing.T) {
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Run(ctx, ini.ID, ini.Description); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Advance(ctx, ini.ID); err != nil {
		t.Fatal(err)
	}
	beforeVersions, beforeLatest, beforeCodes := planState(t, eng, ini.ID)
	if beforeVersions != 1 || len(beforeCodes) == 0 {
		t.Fatalf("fixture: want one plan version and some tasks, got %d versions, tasks %v", beforeVersions, beforeCodes)
	}

	if _, err := eng.RevisePlan(ctx, ini.ID); err != nil {
		t.Fatal(err)
	}
	afterVersions, afterLatest, afterCodes := planState(t, eng, ini.ID)
	if afterVersions != beforeVersions || afterLatest != beforeLatest {
		t.Errorf("an identical plan minted a version: %d versions (latest v%d) -> %d (latest v%d)",
			beforeVersions, beforeLatest, afterVersions, afterLatest)
	}
	if strings.Join(afterCodes, ",") != strings.Join(beforeCodes, ",") {
		t.Errorf("an identical plan renumbered its tasks: %v -> %v", beforeCodes, afterCodes)
	}
}

// TestRecordArtifactVersionAppendsToTheFamily is the store contract the fix
// rests on: a changed body is the next version of the same artifact, the
// previous version is marked superseded by it, and an identical body records
// nothing when asked to skip it.
func TestRecordArtifactVersionAppendsToTheFamily(t *testing.T) {
	_, db, iniID := newExecuteFixture(t)
	ctx := context.Background()
	v1 := &domain.ArtifactVersion{BodyDigest: "digest-a"}
	if wrote, err := db.RecordArtifactVersion(ctx, iniID, domain.ArtifactTechnicalDesign, v1, true); err != nil || !wrote {
		t.Fatalf("first version: wrote=%v err=%v", wrote, err)
	}
	same := &domain.ArtifactVersion{BodyDigest: "digest-a"}
	if wrote, err := db.RecordArtifactVersion(ctx, iniID, domain.ArtifactTechnicalDesign, same, true); err != nil || wrote {
		t.Fatalf("identical body: wrote=%v err=%v, want no new version", wrote, err)
	}
	v2 := &domain.ArtifactVersion{BodyDigest: "digest-b"}
	if wrote, err := db.RecordArtifactVersion(ctx, iniID, domain.ArtifactTechnicalDesign, v2, true); err != nil || !wrote {
		t.Fatalf("changed body: wrote=%v err=%v", wrote, err)
	}
	if v2.Version != 2 || v2.ArtifactID == "" {
		t.Fatalf("changed body: version %d artifact %q, want v2 of the existing artifact", v2.Version, v2.ArtifactID)
	}
	arts, err := db.ListArtifacts(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	var mine int
	for _, a := range arts {
		if a.Kind != domain.ArtifactTechnicalDesign {
			continue
		}
		mine++
		if a.ArtifactID != v2.ArtifactID {
			t.Errorf("v%d belongs to artifact %s, want %s", a.Version, a.ArtifactID, v2.ArtifactID)
		}
	}
	if mine != 2 {
		t.Fatalf("got %d versions, want 2", mine)
	}
	var superseded string
	if err := db.SQL().QueryRow(`SELECT superseded_by FROM artifact_versions WHERE id = ?`, v1.ID).Scan(&superseded); err != nil {
		t.Fatal(err)
	}
	if superseded != v2.ID {
		t.Fatalf("v1.superseded_by = %q, want v2's id", superseded)
	}
}

// TestARevisionNoteJoinsThePlannerAndIsRecordedOnItsRun pins the other half:
// "Ask for a revision" took no input, so the planner regenerated from exactly
// what produced the plan being revised. The note reaches the planner's run,
// and is cleared so it cannot steer anything after this revision.
func TestARevisionNoteJoinsThePlannerAndIsRecordedOnItsRun(t *testing.T) {
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}})
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Run(ctx, ini.ID, ini.Description); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Advance(ctx, ini.ID); err != nil {
		t.Fatal(err)
	}
	eng.SetNoteOverride(ini.ID, "split the import step into its own task")
	if _, err := eng.RevisePlan(ctx, ini.ID); err != nil {
		t.Fatal(err)
	}
	if got := eng.currentNoteOverride(ini.ID); got != "" {
		t.Fatalf("the revision note outlived the revision: %q", got)
	}
	var n int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM runs WHERE initiative_id = ? AND stage = ? AND note = ?`,
		ini.ID, string(StageExecutionPlan), "split the import step into its own task").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d execution-plan runs carry the note, want 1", n)
	}
}

// TestRequestChangesNoteSteersTheTasksNextRun pins "Request changes" taking
// feedback: the note is stored on the change set and the task's next run
// carries it, labelled with the change set it came from -- and only that next
// run, never one after it.
func TestRequestChangesNoteSteersTheTasksNextRun(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	ctx := context.Background()
	task := &domain.Task{InitiativeID: iniID, Title: "Implement core", Statement: "build it", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, "", nil); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.ReviewChangeSetWithNote(ctx, iniID, cs.ID, "approved", false, "looks fine"); err == nil {
		t.Fatal("approve accepted a note it has no run to give to")
	}
	if err := eng.ReviewChangeSetWithNote(ctx, iniID, cs.ID, "changes_requested", false, "use the existing logger"); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetChangeSet(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.ChangeSetChangesRequested || got.ReviewNote != "use the existing logger" {
		t.Fatalf("change set = %s with note %q", got.Status, got.ReviewNote)
	}

	if _, err := eng.Execute(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	rows, err := db.SQL().Query(`SELECT note FROM runs WHERE initiative_id = ? AND stage = ? ORDER BY started_at, rowid`, iniID, "agent:"+task.Code)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var notes []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		notes = append(notes, n)
	}
	if len(notes) != 2 {
		t.Fatalf("got %d agent runs, want 2", len(notes))
	}
	want := "Changes requested on " + cs.HumanID + ": use the existing logger"
	if notes[1] != want {
		t.Fatalf("second run's note = %q, want %q", notes[1], want)
	}
	if priorReviewNote([]domain.ChangeSet{*got, {HumanID: "CHG-2", Status: domain.ChangeSetReviewRequired, CreatedAt: got.CreatedAt.Add(1)}}) != "" {
		t.Fatal("a note was replayed after a later change set answered it")
	}
}

// ---- check feedback (F3.3): what the next run's brief says about a failed check ----

// fakeCheckSandbox stands in for the container sandbox: it records how each
// check was run and returns what out says for its command.
type fakeCheckSandbox struct {
	mu   sync.Mutex
	opts []executor.RunOptions
	out  func(cmd string) (output string, exitCode int)
}

func (f *fakeCheckSandbox) Run(_ context.Context, opts executor.RunOptions) (string, string, int, error) {
	f.mu.Lock()
	f.opts = append(f.opts, opts)
	f.mu.Unlock()
	out, code := f.out(opts.Cmd[len(opts.Cmd)-1])
	return out, "", code, nil
}

// briefRecorder wraps the executor to keep the brief each run started with.
type briefRecorder struct {
	executor.Executor
	mu     sync.Mutex
	briefs []string
}

func (b *briefRecorder) Start(ctx context.Context, req executor.Request) (executor.Attempt, error) {
	b.mu.Lock()
	b.briefs = append(b.briefs, req.Brief)
	b.mu.Unlock()
	return b.Executor.Start(ctx, req)
}

// newCheckFeedbackFixture is an engine whose build (`tsc --noEmit`) and tests
// (`go test ./...`) checks run in a fake sandbox that answers with out.
func newCheckFeedbackFixture(t *testing.T, out func(cmd string) (string, int)) (*Engine, *store.DB, string, *fakeCheckSandbox, *briefRecorder) {
	t.Helper()
	return newTitledCheckFeedbackFixture(t, "Fix discount", out)
}

// newTitledCheckFeedbackFixture names the task. The internal executor writes
// the task's title into the file it produces, so the title is how a test puts
// a credential into the change set's content.
func newTitledCheckFeedbackFixture(t *testing.T, title string, out func(cmd string) (string, int)) (*Engine, *store.DB, string, *fakeCheckSandbox, *briefRecorder) {
	t.Helper()
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{
		Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3},
		Check:    config.CheckConfig{Image: "alpine:3.20"},
		BuildCmd: "tsc --noEmit", TestCmd: "go test ./...",
	})
	eng.SetWorkRoot(t.TempDir())
	eng.SetWorkspaceRoot(t.TempDir())
	sb := &fakeCheckSandbox{out: out}
	eng.checkSandbox = func(string) sandboxRunner { return sb }
	rec := &briefRecorder{}
	eng.testWrapExecutor = func(ex executor.Executor) executor.Executor { rec.Executor = ex; return rec }
	ctx := context.Background()
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{InitiativeID: ini.ID, Title: title, Statement: "apply the discount", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, "", nil); err != nil {
		t.Fatal(err)
	}
	return eng, db, ini.ID, sb, rec
}

// failingTests answers the tests check with the go-json fixture and exit 1,
// and everything else with success.
func failingTests(t *testing.T) func(string) (string, int) {
	fixture := checkoutFixture(t, "go-json.txt")
	return func(cmd string) (string, int) {
		if strings.HasPrefix(cmd, "go test") {
			return fixture, 1
		}
		return "", 0
	}
}

func executeRejected(t *testing.T, eng *Engine, iniID string) domain.ChangeSet {
	t.Helper()
	cs, err := eng.Execute(context.Background(), iniID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Status != domain.ChangeSetRejected {
		t.Fatalf("%s = %s, want rejected", cs.HumanID, cs.Status)
	}
	return cs
}

func agentRunIDs(t *testing.T, db *store.DB, iniID string) []string {
	t.Helper()
	rows, err := db.SQL().Query(`SELECT id FROM runs WHERE initiative_id = ? AND stage LIKE 'agent:%' ORDER BY started_at, rowid`, iniID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func checkResultEvents(t *testing.T, db *store.DB, runID string) []domain.RunEvent {
	t.Helper()
	evs, err := db.ListAllRunEvents(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	var out []domain.RunEvent
	for _, ev := range evs {
		if strings.HasPrefix(ev.Title, "Check results from") {
			out = append(out, ev)
		}
	}
	return out
}

// TestRejectedTestsCheckFeedsTheNextRunsBrief is F3.3's core: a change set
// rejected because its tests failed hands the failing test's output to the
// task's next run, as a brief section of its own and one harness message on
// the run -- and the run's recorded note stays what a human wrote.
func TestRejectedTestsCheckFeedsTheNextRunsBrief(t *testing.T) {
	eng, db, iniID, sb, rec := newCheckFeedbackFixture(t, failingTests(t))
	ctx := context.Background()

	cs1 := executeRejected(t, eng, iniID)
	executeRejected(t, eng, iniID)

	if len(rec.briefs) != 2 {
		t.Fatalf("got %d briefs, want 2", len(rec.briefs))
	}
	if strings.Contains(rec.briefs[0], "previous attempt") {
		t.Fatalf("the first run has no previous attempt, but its brief says:\n%s", rec.briefs[0])
	}
	brief := rec.briefs[1]
	for _, want := range []string{
		"Result of the previous attempt (" + cs1.HumanID + "), verified by the harness",
		"- tests: FAIL (exit code 1). Baseline not measured:",
		"    bad_test.go:8: Discount(100, 5) = 90, want 95\n--- FAIL: TestDiscount",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the second brief is missing %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, `"Action"`) || strings.Contains(brief, "- build: FAIL") || strings.Contains(brief, "do not do that again") {
		t.Errorf("the second brief carries more than the failed tests' output:\n%s", brief)
	}

	// The /repo rule: the check ran with the work root and nothing else.
	if len(sb.opts) < 2 {
		t.Fatalf("the fake sandbox ran %d checks, want build and tests", len(sb.opts))
	}
	for _, o := range sb.opts {
		if o.RepoRoot != "" {
			t.Fatalf("a check mounted the project at /repo: %+v", o)
		}
	}
	findings, err := db.ListFindingsByTarget(ctx, "change_set", cs1.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		if f.Category == "tests" && !strings.Contains(f.Evidence, "\n"+checkNoProjectMount+"\n") {
			t.Fatalf("the tests evidence does not record that no project was mounted:\n%.300s", f.Evidence)
		}
	}

	runs := agentRunIDs(t, db, iniID)
	if len(runs) != 2 {
		t.Fatalf("got %d agent runs, want 2", len(runs))
	}
	if evs := checkResultEvents(t, db, runs[0]); len(evs) != 0 {
		t.Fatalf("the first run has check results: %+v", evs)
	}
	evs := checkResultEvents(t, db, runs[1])
	if len(evs) != 1 {
		t.Fatalf("the second run has %d check-result events, want 1", len(evs))
	}
	if ev := evs[0]; ev.Kind != domain.RunEventMessage || ev.Source != domain.RunEventSourceHarness ||
		ev.Title != "Check results from "+cs1.HumanID || !strings.Contains(ev.Detail, "bad_test.go:8: Discount") {
		t.Fatalf("event = %+v", ev)
	}
	var note string
	if err := db.SQL().QueryRow(`SELECT note FROM runs WHERE id = ?`, runs[1]).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if note != "" {
		t.Fatalf("the run's note should stay what a human wrote, got %q", note)
	}
}

// TestCheckFeedbackBriefStaysWithinTheOutputBudget runs the whole path over a
// 1 MiB `go test -json` output (stored whole) plus a build failure: each
// check's excerpt is at most 3 KiB and the brief carries at most 6 KiB of
// output.
func TestCheckFeedbackBriefStaysWithinTheOutputBudget(t *testing.T) {
	big := bigGoTestJSON(t)
	tsc := checkoutFixture(t, "tsc.txt") + strings.Repeat("src/x.ts(1,1): error TS2304: Cannot find name 'y'.\n", 200)
	eng, _, iniID, _, rec := newCheckFeedbackFixture(t, func(cmd string) (string, int) {
		if strings.HasPrefix(cmd, "go test") {
			return big, 1
		}
		return tsc, 2
	})
	executeRejected(t, eng, iniID)
	executeRejected(t, eng, iniID)

	blocks := fencedBlocks(rec.briefs[1])
	if len(blocks) != 2 {
		t.Fatalf("want an excerpt for build and for tests, got %d in:\n%s", len(blocks), rec.briefs[1])
	}
	total := 0
	for _, b := range blocks {
		if len(b) > checkExcerptMax {
			t.Errorf("an excerpt is %d bytes, over %d", len(b), checkExcerptMax)
		}
		total += len(b)
	}
	if total > checkFeedbackMax {
		t.Errorf("the brief carries %d bytes of check output, over %d", total, checkFeedbackMax)
	}
	if !strings.HasPrefix(blocks[0], "src/cart/total.ts(14,7): error TS2322") {
		t.Errorf("the build excerpt does not start at the first tsc error:\n%s", blocks[0])
	}
	if !strings.HasPrefix(blocks[1], "    bad_test.go:8: Discount(100, 5) = 90, want 95") {
		t.Errorf("the tests excerpt does not start at the failing test:\n%.200s", blocks[1])
	}
}

// TestBlastRadiusRejectionAddsNoCheckSection: a change set refused for its
// size ran no checks, so there is nothing verified to pass on.
func TestBlastRadiusRejectionAddsNoCheckSection(t *testing.T) {
	eng, _, iniID, sb, rec := newCheckFeedbackFixture(t, failingTests(t))
	extra := make([]string, 11) // + hello.txt = 12, over the default limit of 10
	for i := range extra {
		extra[i] = fmt.Sprintf("src/extra-%02d.txt", i)
	}
	eng.testExtraFiles = extra
	executeRejected(t, eng, iniID)
	executeRejected(t, eng, iniID)
	if len(sb.opts) != 0 {
		t.Fatalf("a blast-radius rejection ran %d checks", len(sb.opts))
	}
	if strings.Contains(rec.briefs[1], "previous attempt") {
		t.Fatalf("a blast-radius rejection added a check section:\n%s", rec.briefs[1])
	}
}

// TestSecretRejectionAddsNoCheckSection: a change set rejected for a secret in
// its own content ran no checks either.
func TestSecretRejectionAddsNoCheckSection(t *testing.T) {
	const secret = "AKIAIOSFODNN7EXAMPLE"
	eng, _, iniID, sb, rec := newTitledCheckFeedbackFixture(t, "Add key "+secret, failingTests(t))
	executeRejected(t, eng, iniID)
	executeRejected(t, eng, iniID)
	if len(sb.opts) != 0 {
		t.Fatalf("a secret-denied change set ran %d checks", len(sb.opts))
	}
	if strings.Contains(rec.briefs[1], "previous attempt") || strings.Contains(rec.briefs[1], secret) {
		t.Fatalf("a secret rejection added a check section or leaked:\n%s", rec.briefs[1])
	}
}

// TestSweptCheckOutputNeverReachesTheBrief: a credential printed by the tests
// is escalated as secret_sweep by the existing sweep, and the next brief says
// the check failed without any of its output.
func TestSweptCheckOutputNeverReachesTheBrief(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	fixture := checkoutFixture(t, "go-json.txt")
	eng, db, iniID, _, rec := newCheckFeedbackFixture(t, func(cmd string) (string, int) {
		if strings.HasPrefix(cmd, "go test") {
			return fixture + `{"Action":"output","Package":"example.com/shop/bad","Test":"TestDiscount","Output":"token ` + secret + `\n"}` + "\n", 1
		}
		return "", 0
	})
	eng.SetRedactor(security.NewRedactor()) // the daemon always has one; the test engine does not
	ctx := context.Background()
	cs1 := executeRejected(t, eng, iniID)

	findings, err := db.ListFindingsByTarget(ctx, "change_set", cs1.ID)
	if err != nil {
		t.Fatal(err)
	}
	var escalated, dedicated bool
	for _, f := range findings {
		if f.Category == "tests" && f.Code == domain.DenyCodeSecretSweep {
			escalated = true
		}
		if f.Category == "secret_sweep" && f.SecretPath == "output of tests" {
			dedicated = true
		}
		if strings.Contains(f.Evidence, secret) {
			t.Fatalf("a %s finding stored the credential", f.Category)
		}
	}
	if !escalated || !dedicated {
		t.Fatalf("the sweep did not escalate the tests output as secret_sweep (check finding: %v, dedicated finding: %v)", escalated, dedicated)
	}

	executeRejected(t, eng, iniID)
	brief := rec.briefs[1]
	if !strings.Contains(brief, "- tests: FAIL") || !strings.Contains(brief, "Output withheld: the credential sweep matched") {
		t.Fatalf("the brief should say the check failed and its output is withheld:\n%s", brief)
	}
	for _, leak := range []string{secret, "ghp_", "Discount(100, 5)", "```"} {
		if strings.Contains(brief, leak) {
			t.Fatalf("swept check output reached the brief (%q):\n%s", leak, brief)
		}
	}
	runs := agentRunIDs(t, db, iniID)
	for _, ev := range checkResultEvents(t, db, runs[1]) {
		if strings.Contains(ev.Detail, secret) || strings.Contains(ev.Detail, "Discount(100, 5)") {
			t.Fatalf("swept check output reached the run view: %+v", ev)
		}
	}
}

// TestCheckFeedbackNamesTheSuppressionThePreviousAttemptAdded: a change set
// that failed its tests after deleting a test is told not to do that again.
func TestCheckFeedbackNamesTheSuppressionThePreviousAttemptAdded(t *testing.T) {
	eng, _, iniID, _, rec := newCheckFeedbackFixture(t, failingTests(t))
	if err := os.MkdirAll(filepath.Join(eng.workspaceRoot, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(eng.workspaceRoot, "p", "parse_test.go"), []byte(parseTestBase), 0o644); err != nil {
		t.Fatal(err)
	}
	// The internal executor overwrites the file: TestParse is gone.
	eng.testExtraFiles = []string{"p/parse_test.go"}
	executeRejected(t, eng, iniID)
	executeRejected(t, eng, iniID)
	want := "The previous attempt added test removals (test_removed); do not do that again."
	if !strings.Contains(rec.briefs[1], want) {
		t.Fatalf("the brief does not name the removed test:\n%s", rec.briefs[1])
	}
	if strings.Contains(rec.briefs[0], "do not do that again") {
		t.Fatal("the first run was told about a previous attempt")
	}
}

// TestCheckFeedbackComesBeforeTheHumanNote: the section and the human's note
// are separate things in the brief, and the note keeps the last word.
func TestCheckFeedbackComesBeforeTheHumanNote(t *testing.T) {
	eng, _, iniID, _, rec := newCheckFeedbackFixture(t, failingTests(t))
	executeRejected(t, eng, iniID)
	eng.SetNoteOverride(iniID, "use the existing helper")
	executeRejected(t, eng, iniID)
	brief := rec.briefs[1]
	i, j := strings.Index(brief, "Result of the previous attempt"), strings.Index(brief, "Note from the human, for this run only:\nuse the existing helper")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("want the check section, then the human note:\n%s", brief)
	}
	if strings.Contains(brief[j:], "bad_test.go") {
		t.Fatalf("check output leaked into the human note:\n%s", brief[j:])
	}
}

// TestCredentialCutByTheEvidenceCapIsStillSwept: the build check keeps 2000
// bytes of its output. A credential that straddles that cut must be seen by
// the sweep (which reads the whole output) and must not leave its first half in
// the stored evidence or the next brief.
func TestCredentialCutByTheEvidenceCapIsStillSwept(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	out := strings.Repeat("x", 1985) + " " + secret + "\nsrc/a.ts(1,1): error TS2304: Cannot find name 'y'.\n"
	eng, db, iniID, _, rec := newCheckFeedbackFixture(t, func(cmd string) (string, int) {
		if strings.HasPrefix(cmd, "tsc") {
			return out, 1
		}
		return "", 0
	})
	eng.SetRedactor(security.NewRedactor())
	cs1 := executeRejected(t, eng, iniID)
	findings, err := db.ListFindingsByTarget(context.Background(), "change_set", cs1.ID)
	if err != nil {
		t.Fatal(err)
	}
	var escalated bool
	for _, f := range findings {
		if f.Category == "build" {
			escalated = f.Code == domain.DenyCodeSecretSweep
			if strings.Contains(f.Evidence, "ghp_") {
				t.Fatalf("the stored evidence kept the first half of the credential:\n%.80s", f.Evidence[len(f.Evidence)-80:])
			}
		}
	}
	if !escalated {
		t.Fatal("the sweep did not see the credential the evidence cap cut in half")
	}
	executeRejected(t, eng, iniID)
	if brief := rec.briefs[1]; strings.Contains(brief, "ghp_") || !strings.Contains(brief, "Output withheld: the credential sweep matched") {
		t.Fatalf("the brief should withhold the build output:\n%s", brief)
	}
}
