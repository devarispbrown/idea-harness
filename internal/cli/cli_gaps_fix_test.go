package cli

import (
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// Tests for the CLI gaps found by the UX pass (docs-vs-behavior audit):
// each pins one behavior that was wrong.

// TestShowChangeNamesTaskAndFilesAndPrintsDiff: `idea show change CHG-1`
// printed a raw task hash and a patch digest, so there was nothing to approve
// against; `--diff` prints the unified diff, and `--export` (which was
// silently ignored here) is refused.
func TestShowChangeNamesTaskAndFilesAndPrintsDiff(t *testing.T) {
	f := newFakeDaemon(t)
	f.json("GET /api/v1/projects/{projectId}/change-sets/{id}", cliChangeSet{
		ID: "cs-1", HumanID: "CHG-1", InitiativeID: "ini-1", TaskID: "task-1", Status: "review_required",
		PatchDigest: "sha256:abc",
	})
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/tasks", []cliTask{
		{ID: "task-1", Code: "TASK-1", Title: "Add the recipe list"},
	})
	f.json("GET /api/v1/projects/{projectId}/change-sets/{id}/diff", map[string]any{
		"patch":       "--- a/list.txt\n+++ b/list.txt\n@@ -0,0 +1 @@\n+tomato soup\n",
		"files":       []map[string]any{{"path": "list.txt", "change_type": "add"}},
		"total_files": 1,
		"truncated":   false,
	})

	out, _, err := run(t, "show", "change", "CHG-1")
	if err != nil {
		t.Fatalf("show change: %v", err)
	}
	for _, want := range []string{"TASK-1 Add the recipe list", "list.txt", "--diff"} {
		if !strings.Contains(out, want) {
			t.Errorf("show change missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "task-1") || strings.Contains(out, "tomato soup") {
		t.Errorf("show change printed a raw task id or the whole diff without --diff:\n%s", out)
	}

	out, _, err = run(t, "show", "change", "CHG-1", "--diff")
	if err != nil {
		t.Fatalf("show change --diff: %v", err)
	}
	if !strings.Contains(out, "+tomato soup") {
		t.Errorf("--diff did not print the patch:\n%s", out)
	}

	if _, _, err = run(t, "show", "change", "CHG-1", "--export"); err == nil {
		t.Error("--export on a change set was accepted and ignored")
	}
	if _, _, err = run(t, "show", "tasks", "--diff"); err == nil {
		t.Error("--diff on show tasks was accepted and ignored")
	}
}

// TestTasksListShowsNewestChangeSetNotTheFirst: the CHG column showed the
// first change set a task ever had ("CHG-1 superseded") while CHG-3 was current.
func TestTasksListShowsNewestChangeSetNotTheFirst(t *testing.T) {
	csets := []cliChangeSet{
		{HumanID: "CHG-1", TaskID: "t1", CreatedAt: "2026-01-01T10:00:00Z", Status: "superseded"},
		{HumanID: "CHG-3", TaskID: "t1", CreatedAt: "2026-01-01T12:00:00Z", Status: "review_required"},
		{HumanID: "CHG-2", TaskID: "t1", CreatedAt: "2026-01-01T11:00:00Z", Status: "rejected"},
		{HumanID: "CHG-4", TaskID: "t2", CreatedAt: "2026-01-01T09:00:00Z", Status: "applied"},
	}
	got := newestChangeSetByTask(csets)
	if got["t1"].HumanID != "CHG-3" {
		t.Errorf("t1 newest = %s, want CHG-3", got["t1"].HumanID)
	}
	if got["t2"].HumanID != "CHG-4" {
		t.Errorf("t2 newest = %s, want CHG-4", got["t2"].HumanID)
	}
	// Same timestamp: the higher CHG number wins (CHG-10 beats CHG-9).
	tie := []cliChangeSet{
		{HumanID: "CHG-9", TaskID: "t", CreatedAt: "x"},
		{HumanID: "CHG-10", TaskID: "t", CreatedAt: "x"},
	}
	if got := newestChangeSetByTask(tie)["t"].HumanID; got != "CHG-10" {
		t.Errorf("tie newest = %s, want CHG-10", got)
	}
}

// TestDaemonStopWhenAlreadyStoppedSucceeds: stopping a stopped daemon is the
// state the caller asked for; it exited 6.
func TestDaemonStopWhenAlreadyStoppedSucceeds(t *testing.T) {
	// A state dir with no pidfile and a port nothing answers on.
	t.Setenv("IDEA_HARNESS_STATE", t.TempDir())
	t.Setenv("IDEA_HARNESS_ADDR", "127.0.0.1:1")
	out, _, err := run(t, "daemon", "stop")
	if err != nil {
		t.Fatalf("daemon stop on a stopped daemon failed: %v", err)
	}
	if !strings.Contains(out, "not running") {
		t.Errorf("no message that nothing was running:\n%s", out)
	}
}

// TestListenFailureCauseDistinguishesInUseFromOthers: doctor said "in use by
// another process" for any listen error, including permission denied.
func TestListenFailureCauseDistinguishesInUseFromOthers(t *testing.T) {
	inUse := &net.OpError{Op: "listen", Err: syscall.EADDRINUSE}
	if got := listenFailureCause(inUse); !strings.Contains(got, "in use") {
		t.Errorf("EADDRINUSE cause = %q", got)
	}
	denied := &net.OpError{Op: "listen", Err: syscall.EACCES}
	got := listenFailureCause(denied)
	if strings.Contains(got, "in use") || !strings.Contains(got, "permission denied") {
		t.Errorf("EACCES cause = %q", got)
	}
	other := errors.New("invalid port")
	if got := listenFailureCause(other); strings.Contains(got, "in use") {
		t.Errorf("generic error blamed on another process: %q", got)
	}
}

// TestHelpTopicShowsThatCommandsHelp: `idea help status` printed the whole
// command list and ignored the topic.
func TestHelpTopicShowsThatCommandsHelp(t *testing.T) {
	out, _, err := run(t, "help", "status")
	if err != nil {
		t.Fatalf("help status: %v", err)
	}
	if !strings.Contains(out, "idea status") || strings.Contains(out, "Quickstart") {
		t.Errorf("help status is not the status command's help:\n%s", out)
	}
	if _, _, err := run(t, "help", "nosuchcommand"); err == nil {
		t.Error("help for an unknown command succeeded")
	}
}

// TestSetupModelBogusHintNamesSetup: the hint named the deprecated
// `idea model --help`.
func TestSetupModelBogusHintNamesSetup(t *testing.T) {
	_, _, err := run(t, "setup", "model", "bogus")
	if err == nil {
		t.Fatal("setup model bogus succeeded")
	}
	r := classify(err)
	if strings.Contains(r.Hint, "`idea model --help`") || !strings.Contains(r.Hint, "idea setup model --help") {
		t.Errorf("hint = %q", r.Hint)
	}
}

// TestClassifyStripsEnginePackagePrefix: "workflow: " leaked into messages.
func TestClassifyStripsEnginePackagePrefix(t *testing.T) {
	r := classify(errors.New("workflow: cannot approve CHG-1: not ready"))
	if strings.Contains(r.Message, "workflow:") {
		t.Errorf("message still carries the package prefix: %q", r.Message)
	}
}

// TestMissingInputsAreUsageErrors: a missing --doc file or init directory is
// bad input (exit 2), not a tool failure (exit 1).
func TestMissingInputsAreUsageErrors(t *testing.T) {
	newFakeDaemon(t)
	for _, args := range [][]string{
		{"new", "an idea", "--doc", "nope.pdf"},
		{"init", "no-such-dir"},
	} {
		_, _, err := run(t, args...)
		if err == nil {
			t.Fatalf("%v succeeded", args)
		}
		if code := classify(err).ExitCode; code != 2 {
			t.Errorf("%v exit code = %d (%v), want 2", args, code, err)
		}
	}
}

// TestApprovePRDAlreadyApprovedIsAConflict: `approve PRD` on an approved PRD
// exited 0 and said "✓ PRD approved" while `approve PLAN` exited 4.
func TestApprovePRDAlreadyApprovedIsAConflict(t *testing.T) {
	f := newFakeDaemon(t)
	f.initiatives = []map[string]any{{"id": "ini-1", "title": "Recipes", "status": "approved"}}
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}", map[string]any{"id": "ini-1", "title": "Recipes", "status": "approved"})
	_, _, err := run(t, "approve", "PRD")
	if err == nil {
		t.Fatal("approve PRD on an approved PRD succeeded")
	}
	if code := classify(err).ExitCode; code != 4 {
		t.Errorf("exit code = %d, want 4 (%v)", code, err)
	}
	if f.asked("POST /api/v1/projects/p1/initiatives/ini-1/approve") {
		t.Error("the approval was posted anyway")
	}
}

// TestInboxItemsAreOrderedLikeTheWebUI: approval first.
func TestInboxItemsAreOrderedLikeTheWebUI(t *testing.T) {
	items := []cliInboxItem{
		{ID: "q", Kind: "question", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "d2", Kind: "decision", CreatedAt: "2026-01-02T00:00:00Z"},
		{ID: "d1", Kind: "decision", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "a", Kind: "approval", CreatedAt: "2026-01-03T00:00:00Z"},
		{ID: "z", Kind: "mystery", CreatedAt: "2026-01-01T00:00:00Z"},
	}
	sortInboxItems(items)
	var got []string
	for _, it := range items {
		got = append(got, it.ID)
	}
	if want := "a d1 d2 q z"; strings.Join(got, " ") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
}

// TestVerifyWithoutVerdictSaysItRecordedNothing.
func TestVerifyWithoutVerdictSaysItRecordedNothing(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.verifyCoverage = map[string]any{"status": "approved", "coverage": []map[string]any{
		{"code": "REQ-1", "pass": 1, "total": 1, "status": "verified"},
	}}
	out, _, err := run(t, "verify", "REQ-1", "--no-measure")
	if err != nil {
		t.Fatalf("verify REQ-1: %v", err)
	}
	if !strings.Contains(out, "no verdict given") {
		t.Errorf("no note that nothing was recorded:\n%s", out)
	}
}

// TestShowPlanBeforePlanningDoesNotSayRunNew: an initiative exists, so
// `idea new` is the wrong pointer.
func TestShowPlanBeforePlanningDoesNotSayRunNew(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/artifacts", []cliArtifact{})
	_, _, err := run(t, "show", "plan")
	if err == nil {
		t.Fatal("show plan with no plan succeeded")
	}
	if strings.Contains(err.Error(), "idea new") || !strings.Contains(err.Error(), "idea run") {
		t.Errorf("error = %v", err)
	}
}

// TestWatchJSONAutopilotOffKeepsTheObject: the daemon answers "off" also for an
// initiative autopilot already ran; that object must survive.
func TestWatchJSONAutopilotOffKeepsTheObject(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET "+apStatusPath, map[string]any{
		"enabled": false, "state": "off", "why": "daemon says off",
		"branch": "idea/x", "driven": true, "tasks": []map[string]any{{"code": "TASK-1"}},
	})
	out, _, err := run(t, "watch", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"branch":"idea/x"`) || !strings.Contains(out, "daemon says off") {
		t.Errorf("an initiative autopilot ran lost its object or why: %s", out)
	}
}

func TestWatchJSONAutopilotOffWithNothingToReportSaysSo(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET "+apStatusPath, map[string]any{"enabled": false, "state": "off", "why": "off"})
	out, _, err := run(t, "watch", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no autopilot run to stream") {
		t.Errorf("why not clarified: %s", out)
	}
}

func TestShowChangeDiffFailureIsAnError(t *testing.T) {
	f := newFakeDaemon(t)
	f.json("GET /api/v1/projects/{projectId}/change-sets/{id}", cliChangeSet{ID: "cs-1", HumanID: "CHG-1", Status: "review_required"})
	f.fail("GET /api/v1/projects/{projectId}/change-sets/{id}/diff", 500, "boom")
	if _, _, err := run(t, "show", "change", "CHG-1", "--diff"); err == nil {
		t.Error("--diff with an unreadable diff exited 0")
	}
	if _, _, err := run(t, "show", "change", "CHG-1"); err != nil {
		t.Errorf("plain show change failed on an unreadable diff: %v", err)
	}
	if _, _, err := run(t, "show", "changes", "--diff"); err == nil {
		t.Error("--diff on the change-set list was accepted")
	}
	if _, _, err := run(t, "show", "change", "CHG-1", "--diff", "--json"); err == nil {
		t.Error("--diff with --json was accepted")
	}
}

// TestChangeSetNewerParsesTimestamps: ".5Z" sorts before "Z" as a string.
func TestChangeSetNewerParsesTimestamps(t *testing.T) {
	a := cliChangeSet{HumanID: "CHG-1", CreatedAt: "2026-01-01T10:00:00Z"}
	b := cliChangeSet{HumanID: "CHG-2", CreatedAt: "2026-01-01T10:00:00.5Z"}
	if !changeSetNewer(b, a) || changeSetNewer(a, b) {
		t.Error("fractional-second timestamp not ordered after the whole second")
	}
}

func TestDaemonStopWithStalePidfileSucceeds(t *testing.T) {
	t.Setenv("IDEA_HARNESS_STATE", t.TempDir())
	t.Setenv("IDEA_HARNESS_ADDR", "127.0.0.1:1")
	// A live pid (this process) with nothing answering: it must not be signalled.
	if err := os.WriteFile(pidPath(), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "daemon", "stop"); err != nil {
		t.Fatalf("stale pidfile: %v", err)
	}
	if _, err := os.Stat(pidPath()); err == nil {
		t.Error("stale pidfile not removed")
	}
}

func TestClassifyStripsOnlyALeadingPrefix(t *testing.T) {
	if got := classify(errors.New("advance: workflow: x")).Message; got != "advance: workflow: x" {
		t.Errorf("mid-string text altered: %q", got)
	}
}

func TestHelpTopicRefusesFormat(t *testing.T) {
	if _, _, err := run(t, "help", "status", "--format=md"); err == nil {
		t.Error("--format accepted with a help topic")
	}
}

func TestDocsURLUsesTagOnlyForReleases(t *testing.T) {
	if got := docsURL("cli.md"); !strings.HasSuffix(got, "/docs/cli.md") {
		t.Errorf("docsURL = %q", got)
	}
	if !releaseTagRE.MatchString("v1.2.3") || releaseTagRE.MatchString("v0.0.0-20240101-abc") || releaseTagRE.MatchString("dev") {
		t.Error("release tag matcher wrong")
	}
}
