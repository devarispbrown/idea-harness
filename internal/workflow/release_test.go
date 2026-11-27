package workflow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// autopilotFixture is an engine with autopilot configured, over a real git
// repository on branch main holding seed.txt, plus one initiative.
func autopilotFixture(t *testing.T, ap config.AutopilotConfig) (*Engine, *store.DB, string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	cfg := config.HarnessConfig{
		Network:   config.NetworkDisabled,
		Review:    config.ReviewConfig{MaxCycles: 3},
		Autopilot: ap,
	}
	eng, db := newTestEngine(t, model.NewFakeProvider(), cfg)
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
	ini := &domain.Initiative{Title: "CSV export", Description: "CSV export"}
	if err := db.CreateInitiative(context.Background(), ini); err != nil {
		t.Fatal(err)
	}
	return eng, db, ini.ID, workspace
}

func autopilotOn() config.AutopilotConfig {
	return config.AutopilotConfig{Enabled: true, MaxRoundsPerTask: 3, MaxReleaseMinutes: 60}
}

// executeAndApply runs one task through execute -> approve -> apply.
func executeAndApply(t *testing.T, eng *Engine, db *store.DB, iniID, title string) *domain.ChangeSet {
	t.Helper()
	return applyApprovedTitled(t, eng, db, iniID, title)
}

func eventOperations(t *testing.T, db *store.DB, iniID string) []string {
	t.Helper()
	rows, err := db.ListEventsForInitiative(context.Background(), iniID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var ops []string
	for _, r := range rows {
		if r.EventType == autopilotEvent {
			ops = append(ops, r.Operation)
		}
	}
	return ops
}

// TestAutopilotWorktree is AC-8 (autopilot commits in its worktree, never in
// the user's checkout) and AC-23 as amended (a non-git project is refused, a
// dirty one is a warning).
func TestAutopilotWorktree(t *testing.T) {
	ctx := context.Background()

	t.Run("a project that is not a git repository is refused", func(t *testing.T) {
		eng, db := newTestEngine(t, model.NewFakeProvider(), config.HarnessConfig{
			Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}, Autopilot: autopilotOn(),
		})
		eng.SetWorkRoot(t.TempDir())
		workspace := t.TempDir()
		eng.SetWorkspaceRoot(workspace)
		ini := &domain.Initiative{Title: "x", Description: "x"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		task := &domain.Task{InitiativeID: ini.ID, Title: "t", Statement: "s", Priority: domain.PriorityMust}
		if err := db.CreateTask(ctx, task, "", nil); err != nil {
			t.Fatal(err)
		}
		_, err := eng.Execute(ctx, ini.ID)
		if err == nil || !strings.Contains(err.Error(), "git repository") {
			t.Fatalf("Execute error = %v, want a refusal naming the git repository", err)
		}
		if entries, _ := os.ReadDir(workspace); len(entries) != 0 {
			t.Fatalf("the refused run wrote into the workspace: %v", entries)
		}
	})

	t.Run("a repository with no commit is refused", func(t *testing.T) {
		eng, db := newTestEngine(t, model.NewFakeProvider(), config.HarnessConfig{
			Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}, Autopilot: autopilotOn(),
		})
		eng.SetWorkRoot(t.TempDir())
		workspace := t.TempDir()
		gitOutTest(t, workspace, "init", "-q", "-b", "main")
		eng.SetWorkspaceRoot(workspace)
		ini := &domain.Initiative{Title: "x", Description: "x"}
		if err := db.CreateInitiative(ctx, ini); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.EnsureAutopilotWorkspace(ctx, ini.ID); err == nil || !strings.Contains(err.Error(), "no commit") {
			t.Fatalf("error = %v, want a refusal naming the missing commit", err)
		}
	})

	t.Run("autopilot off leaves the project root alone", func(t *testing.T) {
		eng, _, iniID, workspace := autopilotFixture(t, config.AutopilotConfig{})
		ws, err := eng.EnsureAutopilotWorkspace(ctx, iniID)
		if err != nil || ws != nil {
			t.Fatalf("EnsureAutopilotWorkspace = %+v, %v; want nil, nil", ws, err)
		}
		if eng.rootFor(iniID) != workspace {
			t.Fatal("rootFor must be the project root with autopilot off")
		}
	})

	t.Run("work lands in the worktree and the checkout is untouched", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		// Uncommitted work in the user's checkout: a warning, not a refusal.
		if err := os.WriteFile(filepath.Join(workspace, "seed.txt"), []byte("seed, edited"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace, "draft.txt"), []byte("draft"), 0o644); err != nil {
			t.Fatal(err)
		}
		headBefore := gitOutTest(t, workspace, "rev-parse", "HEAD")

		cs := executeAndApply(t, eng, db, iniID, "Implement core")
		if cs.GitCommitSHA == "" {
			t.Fatalf("no commit recorded; warning = %q", cs.GitCommitWarning)
		}

		wtDir := filepath.Join(workspace, ".idea", "worktrees", "csv-export")
		if got := eng.rootFor(iniID); got != wtDir {
			t.Fatalf("rootFor = %q, want %q", got, wtDir)
		}
		if got := gitOutTest(t, wtDir, "symbolic-ref", "--short", "HEAD"); got != "idea/csv-export" {
			t.Fatalf("worktree branch = %q", got)
		}
		// The change landed in the worktree, as one commit with the M10 subject.
		if _, err := os.Stat(filepath.Join(wtDir, "hello.txt")); err != nil {
			t.Fatalf("hello.txt missing from the worktree: %v", err)
		}
		task := mustFirstTask(t, db, iniID)
		want := task.Code + ": Implement core (" + cs.HumanID + ")"
		if got := gitOutTest(t, wtDir, "log", "-1", "--pretty=format:%s"); got != want {
			t.Fatalf("commit subject = %q, want %q", got, want)
		}
		// The user's checkout: same HEAD, no hello.txt, same dirty files.
		if gitOutTest(t, workspace, "rev-parse", "HEAD") != headBefore {
			t.Fatal("autopilot committed in the user's checkout")
		}
		if gitOutTest(t, workspace, "symbolic-ref", "--short", "HEAD") != "main" {
			t.Fatal("the user's checkout changed branch")
		}
		if _, err := os.Stat(filepath.Join(workspace, "hello.txt")); err == nil {
			t.Fatal("hello.txt was written into the user's checkout")
		}
		if b, _ := os.ReadFile(filepath.Join(workspace, "seed.txt")); string(b) != "seed, edited" {
			t.Fatalf("the user's uncommitted edit changed: %q", b)
		}
		// The warning lists the dirty paths and says they are not in the branch.
		ops := strings.Join(eventOperations(t, db, iniID), "\n")
		for _, want := range []string{"seed.txt", "draft.txt", "not in the autopilot branch"} {
			if !strings.Contains(ops, want) {
				t.Fatalf("journal %q is missing %q", ops, want)
			}
		}
		// The branch is recorded on the initiative, and a second task reuses
		// the same worktree.
		ini, err := db.GetInitiative(ctx, iniID)
		if err != nil || ini.GitBranch != "idea/csv-export" {
			t.Fatalf("initiative branch = %q, %v", ini.GitBranch, err)
		}
		second := executeAndApply(t, eng, db, iniID, "Add a writer")
		if second.GitCommitSHA == "" {
			t.Fatalf("second change set not committed: %q", second.GitCommitWarning)
		}
		if n := strings.Count(gitOutTest(t, workspace, "worktree", "list"), "\n") + 1; n != 2 {
			t.Fatalf("%d worktrees, want the main one and one release worktree", n)
		}

		// After a restart the worktree is found again from the recorded branch.
		eng.release.mu.Lock()
		eng.release.roots = nil
		eng.release.mu.Unlock()
		if got := eng.rootFor(iniID); got != wtDir {
			t.Fatalf("rootFor after a restart = %q, want %q", got, wtDir)
		}
		// Revert restores inside the worktree too.
		if err := eng.RevertChangeSet(ctx, iniID, second.ID); err != nil {
			t.Fatalf("revert: %v", err)
		}
		if _, err := os.Stat(filepath.Join(workspace, "hello.txt")); err == nil {
			t.Fatal("revert touched the user's checkout")
		}
	})

	t.Run("the initiative's quality inputs read the worktree", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		executeAndApply(t, eng, db, iniID, "Implement core")
		snap, err := eng.snapshotQualityInputs(ctx, iniID)
		if err != nil {
			t.Fatal(err)
		}
		defer snap.cleanup()
		if want := filepath.Join(workspace, ".idea", "worktrees", "csv-export"); snap.root != want {
			t.Fatalf("snapshot root = %q, want %q", snap.root, want)
		}
	})
}

func mustFirstTask(t *testing.T, db *store.DB, iniID string) domain.Task {
	t.Helper()
	tasks, err := db.ListTasks(context.Background(), iniID)
	if err != nil || len(tasks) == 0 {
		t.Fatalf("tasks = %v, %v", tasks, err)
	}
	return tasks[0]
}

// finishedRelease runs one task through apply and marks the initiative done.
func finishedRelease(t *testing.T, ap config.AutopilotConfig) (*Engine, *store.DB, string, string) {
	t.Helper()
	eng, db, iniID, workspace := autopilotFixture(t, ap)
	executeAndApply(t, eng, db, iniID, "Implement core")
	if err := db.CompleteInitiative(context.Background(), iniID, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	return eng, db, iniID, workspace
}

// TestAutopilotAutoMerge is AC-27: a finished autopilot release merges --no-ff
// into the branch that was checked out at start, then drops the worktree and
// keeps the branch; every other case skips, records why, and changes nothing.
func TestAutopilotAutoMerge(t *testing.T) {
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		eng, db, iniID, workspace := finishedRelease(t, autopilotOn())
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil || !out.Merged || out.Skipped != "" || !out.WorktreeRemoved || out.MergeSHA == "" {
			t.Fatalf("outcome = %+v, want merged with the worktree removed", out)
		}
		if parents := strings.Fields(gitOutTest(t, workspace, "log", "-1", "--pretty=%P")); len(parents) != 2 {
			t.Fatalf("HEAD has %d parents, want a --no-ff merge commit", len(parents))
		}
		if _, err := os.Stat(filepath.Join(workspace, "hello.txt")); err != nil {
			t.Fatalf("merged work missing from the checkout: %v", err)
		}
		if _, err := os.Stat(filepath.Join(workspace, ".idea", "worktrees", "csv-export")); !os.IsNotExist(err) {
			t.Fatal("the worktree directory was not removed")
		}
		if gitOutTest(t, workspace, "branch", "--list", "idea/csv-export") == "" {
			t.Fatal("the release branch must be kept")
		}
		if gitOutTest(t, workspace, "symbolic-ref", "--short", "HEAD") != "main" {
			t.Fatal("the checkout left main")
		}
		if eng.rootFor(iniID) != workspace {
			t.Fatal("after the merge the initiative's root is the project root")
		}
		if ops := strings.Join(eventOperations(t, db, iniID), "\n"); !strings.Contains(ops, "merged idea/csv-export into main") {
			t.Fatalf("the merge is not journaled: %q", ops)
		}
		// Nothing is left to do a second time.
		if out, err := eng.FinishAutopilot(ctx, iniID); err != nil || out != nil {
			t.Fatalf("second FinishAutopilot = %+v, %v; want nil, nil", out, err)
		}
	})

	t.Run("conflict", func(t *testing.T) {
		eng, db, iniID, workspace := finishedRelease(t, autopilotOn())
		// main grows its own hello.txt after the release started.
		if err := os.WriteFile(filepath.Join(workspace, "hello.txt"), []byte("main's own\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutTest(t, workspace, "add", "hello.txt")
		gitOutTest(t, workspace, "commit", "-q", "-m", "main moves")
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")

		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil || out.Merged || !strings.Contains(out.Skipped, "conflict") {
			t.Fatalf("outcome = %+v, want a skip naming the conflict", out)
		}
		assertCheckoutUntouched(t, workspace, head)
		if !eng.hasReleaseWorktree(iniID) {
			t.Fatal("a skipped merge must keep the worktree")
		}
		if ops := strings.Join(eventOperations(t, db, iniID), "\n"); !strings.Contains(ops, "merge skipped") || !strings.Contains(ops, "conflict") {
			t.Fatalf("the reason is not journaled: %q", ops)
		}
		// The user resolves it on their side; the retry then merges.
		gitOutTest(t, workspace, "rm", "-q", "hello.txt")
		gitOutTest(t, workspace, "commit", "-q", "-m", "main drops its hello.txt")
		retry, err := eng.RetryAutopilotMerge(ctx, iniID)
		if err != nil || retry == nil || !retry.Merged {
			t.Fatalf("retry = %+v, %v; want merged", retry, err)
		}
	})

	t.Run("dirty checkout", func(t *testing.T) {
		eng, _, iniID, workspace := finishedRelease(t, autopilotOn())
		// An untracked file where the merge would write: git refuses.
		if err := os.WriteFile(filepath.Join(workspace, "hello.txt"), []byte("mine, uncommitted\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil || out.Merged || !strings.Contains(out.Skipped, "uncommitted") {
			t.Fatalf("outcome = %+v, want a skip naming uncommitted changes", out)
		}
		if b, _ := os.ReadFile(filepath.Join(workspace, "hello.txt")); string(b) != "mine, uncommitted\n" {
			t.Fatalf("the user's file was changed: %q", b)
		}
		if gitOutTest(t, workspace, "rev-parse", "HEAD") != head {
			t.Fatal("HEAD moved")
		}
	})

	t.Run("a parked task", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		executeAndApply(t, eng, db, iniID, "Implement core")
		// A second task that never ran.
		parked := &domain.Task{InitiativeID: iniID, Title: "Never ran", Statement: "s", Priority: domain.PriorityMust}
		if err := db.CreateTask(ctx, parked, "", nil); err != nil {
			t.Fatal(err)
		}
		if err := db.CompleteInitiative(ctx, iniID, store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil || out.Merged || !strings.Contains(out.Skipped, "parked") || !strings.Contains(out.Skipped, parked.Code) {
			t.Fatalf("outcome = %+v, want a skip naming the parked task", out)
		}
		assertCheckoutUntouched(t, workspace, head)
	})

	t.Run("release_gate on", func(t *testing.T) {
		ap := autopilotOn()
		ap.ReleaseGate = true
		eng, _, iniID, workspace := finishedRelease(t, ap)
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil || out == nil || out.Merged || !strings.Contains(out.Skipped, "release_gate") {
			t.Fatalf("outcome = %+v, %v; want a skip naming release_gate", out, err)
		}
		assertCheckoutUntouched(t, workspace, head)
		// An explicit approval (idea release approve) goes through anyway.
		retry, err := eng.RetryAutopilotMerge(ctx, iniID)
		if err != nil || retry == nil || !retry.Merged {
			t.Fatalf("retry = %+v, %v; want merged", retry, err)
		}
	})

	t.Run("auto_merge off", func(t *testing.T) {
		ap := autopilotOn()
		f := false
		ap.AutoMerge = &f
		eng, _, iniID, workspace := finishedRelease(t, ap)
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil || out == nil || out.Merged || !strings.Contains(out.Skipped, "auto_merge") {
			t.Fatalf("outcome = %+v, %v; want a skip naming auto_merge", out, err)
		}
		assertCheckoutUntouched(t, workspace, head)
	})

	t.Run("an initiative that is not done is left alone", func(t *testing.T) {
		eng, db, iniID, _ := autopilotFixture(t, autopilotOn())
		executeAndApply(t, eng, db, iniID, "Implement core")
		if out, err := eng.FinishAutopilot(ctx, iniID); err != nil || out != nil {
			t.Fatalf("FinishAutopilot = %+v, %v; want nil, nil before the initiative is complete", out, err)
		}
	})

	t.Run("an initiative with no worktree is left alone", func(t *testing.T) {
		eng, _, iniID, _ := autopilotFixture(t, config.AutopilotConfig{})
		if out, err := eng.FinishAutopilot(ctx, iniID); err != nil || out != nil {
			t.Fatalf("FinishAutopilot = %+v, %v; want nil, nil", out, err)
		}
		if _, err := eng.RetryAutopilotMerge(ctx, iniID); err == nil {
			t.Fatal("RetryAutopilotMerge must say there is nothing to merge")
		}
	})
}

// assertCheckoutUntouched fails unless the user's checkout is still at head
// with no merge in progress and no staged change.
func assertCheckoutUntouched(t *testing.T, workspace, head string) {
	t.Helper()
	if gitOutTest(t, workspace, "rev-parse", "HEAD") != head {
		t.Fatal("HEAD moved")
	}
	if _, err := os.Stat(filepath.Join(workspace, ".git", "MERGE_HEAD")); err == nil {
		t.Fatal("a merge was left in progress")
	}
	if staged := gitOutTest(t, workspace, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("staged changes were left behind: %s", staged)
	}
}
