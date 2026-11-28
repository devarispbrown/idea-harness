package workflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// approvedChangeSet executes one task and approves (does not apply) it.
func approvedChangeSet(t *testing.T, eng *Engine, db *store.DB, iniID, title string) *domain.ChangeSet {
	t.Helper()
	ctx := context.Background()
	task := &domain.Task{InitiativeID: iniID, Title: title, Statement: "build it", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, "", nil); err != nil {
		t.Fatal(err)
	}
	// These tests are about what apply does when the worktree is gone, so the
	// change set has to still be waiting to be applied: leave the gate out.
	eng.testSkipAutopilotGate = true
	defer func() { eng.testSkipAutopilotGate = false }()
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	return &cs
}

// TestAutopilotWorktreeMissing is review P1-1: with the release worktree gone,
// apply, revert and restore refuse instead of writing into the user's checkout.
func TestAutopilotWorktreeMissing(t *testing.T) {
	ctx := context.Background()

	t.Run("apply", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		cs := approvedChangeSet(t, eng, db, iniID, "Implement core")
		wt := filepath.Join(workspace, ".idea", "worktrees", "csv-export")
		gitOutTest(t, workspace, "worktree", "remove", "--force", wt)

		err := eng.ApplyChangeSet(ctx, iniID, cs.ID)
		if !errors.Is(err, ErrReleaseWorktreeMissing) || !strings.Contains(err.Error(), "release worktree missing") || !strings.Contains(err.Error(), "`idea release approve` re-adds it") {
			t.Fatalf("ApplyChangeSet error = %v, want release worktree missing", err)
		}
		if _, statErr := os.Stat(filepath.Join(workspace, "hello.txt")); statErr == nil {
			t.Fatal("apply wrote into the user's checkout")
		}
	})

	t.Run("revert and restore", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		cs := executeAndApply(t, eng, db, iniID, "Implement core")
		gitOutTest(t, workspace, "worktree", "remove", "--force", filepath.Join(workspace, ".idea", "worktrees", "csv-export"))

		if err := eng.RevertChangeSet(ctx, iniID, cs.ID); !errors.Is(err, ErrReleaseWorktreeMissing) {
			t.Fatalf("RevertChangeSet error = %v, want release worktree missing", err)
		}
		if reason, _ := eng.RevertBlockedReason(ctx, iniID, cs.ID); !strings.Contains(reason, "release worktree missing") {
			t.Fatalf("RevertBlockedReason = %q", reason)
		}
		digest, err := db.JournalSnapshotDigest(ctx, cs.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := eng.RestoreWorkspace(ctx, cs.ID, digest); !errors.Is(err, ErrReleaseWorktreeMissing) {
			t.Fatalf("RestoreWorkspace error = %v, want release worktree missing", err)
		}
	})

	t.Run("autopilot on with no worktree at all", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		cs := approvedChangeSet(t, eng, db, iniID, "Implement core")
		// Forget the branch, as if the worktree was never made.
		if _, err := db.SQL().Exec(`UPDATE initiatives SET git_branch = '' WHERE id = ?`, iniID); err != nil {
			t.Fatal(err)
		}
		if err := eng.ApplyChangeSet(ctx, iniID, cs.ID); !errors.Is(err, ErrReleaseWorktreeMissing) {
			t.Fatalf("ApplyChangeSet error = %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(workspace, "hello.txt")); statErr == nil {
			t.Fatal("apply wrote into the user's checkout")
		}
	})

	t.Run("a merged release is the user's checkout again", func(t *testing.T) {
		eng, _, iniID, workspace := finishedRelease(t, autopilotOn())
		if out, err := eng.FinishAutopilot(ctx, iniID); err != nil || out == nil || !out.Merged {
			t.Fatalf("FinishAutopilot = %+v, %v", out, err)
		}
		if root, err := eng.releaseRoot(iniID); err != nil || root != workspace {
			t.Fatalf("releaseRoot after the merge = %q, %v; want the project root", root, err)
		}
	})
}

// TestAutopilotRevertIsCommitted is review P1-2: a revert inside the release
// worktree is committed, and a merge never carries reverted code to main or
// goes ahead over an uncommitted revert.
func TestAutopilotRevertIsCommitted(t *testing.T) {
	ctx := context.Background()

	t.Run("the reverted code does not reach main", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		cs := executeAndApply(t, eng, db, iniID, "Implement core")
		if err := eng.RevertChangeSet(ctx, iniID, cs.ID); err != nil {
			t.Fatal(err)
		}
		wt := filepath.Join(workspace, ".idea", "worktrees", "csv-export")
		task := mustFirstTask(t, db, iniID)
		want := "Revert " + task.Code + ": Implement core (" + cs.HumanID + ")"
		if got := gitOutTest(t, wt, "log", "-1", "--pretty=format:%s"); got != want {
			t.Fatalf("revert commit subject = %q, want %q", got, want)
		}
		if status := gitOutTest(t, wt, "status", "--porcelain", "--untracked-files=no"); status != "" {
			t.Fatalf("the revert left tracked changes:\n%s", status)
		}
		// Revert reopens the task; cancel it so the release counts as done.
		if err := db.SetTaskStatus(ctx, task.ID, domain.TaskCancelled); err != nil {
			t.Fatal(err)
		}
		if err := db.CompleteInitiative(ctx, iniID, store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil || out == nil || !out.Merged {
			t.Fatalf("FinishAutopilot = %+v, %v; want merged", out, err)
		}
		if _, err := os.Stat(filepath.Join(workspace, "hello.txt")); err == nil {
			t.Fatal("the reverted file reached main")
		}
	})

	t.Run("an uncommitted tracked change blocks the merge", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		executeAndApply(t, eng, db, iniID, "Implement core")
		wt := filepath.Join(workspace, ".idea", "worktrees", "csv-export")
		if err := os.WriteFile(filepath.Join(wt, "hello.txt"), []byte("edited after the commit"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := db.CompleteInitiative(ctx, iniID, store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")
		for _, explicit := range []bool{false, true} {
			out, err := eng.finishRelease(ctx, iniID, explicit)
			if err != nil || out == nil || out.Merged || !strings.Contains(out.Skipped, "uncommitted tracked changes") {
				t.Fatalf("explicit=%v: outcome = %+v, %v; want a skip naming the uncommitted change", explicit, out, err)
			}
		}
		assertCheckoutUntouched(t, workspace, head)
	})

	t.Run("an applied change set with no commit blocks the merge", func(t *testing.T) {
		eng, db, iniID, workspace := finishedRelease(t, autopilotOn())
		if _, err := db.SQL().Exec(`UPDATE change_sets SET git_commit_sha = '' WHERE initiative_id = ?`, iniID); err != nil {
			t.Fatal(err)
		}
		head := gitOutTest(t, workspace, "rev-parse", "HEAD")
		out, err := eng.FinishAutopilot(ctx, iniID)
		if err != nil || out == nil || out.Merged || !strings.Contains(out.Skipped, "no commit") {
			t.Fatalf("outcome = %+v, %v; want a skip naming the missing commit", out, err)
		}
		assertCheckoutUntouched(t, workspace, head)
	})
}

// TestAutopilotContinuesExistingBranch is review P2-3 and the P3 crash case:
// enabling autopilot mid-initiative continues the initiative's idea/<slug>
// branch, and a worktree left by a crash is adopted, not duplicated as -2.
func TestAutopilotContinuesExistingBranch(t *testing.T) {
	ctx := context.Background()

	t.Run("a branch with earlier commits is the worktree's start", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		gitOutTest(t, workspace, "checkout", "-q", "-b", "idea/csv-export")
		if err := os.WriteFile(filepath.Join(workspace, "earlier.txt"), []byte("from the earlier run"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutTest(t, workspace, "add", "earlier.txt")
		gitOutTest(t, workspace, "commit", "-q", "-m", "earlier work")
		gitOutTest(t, workspace, "checkout", "-q", "main")
		if err := db.SetInitiativeGitBranch(ctx, iniID, "idea/csv-export", store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		ws, err := eng.EnsureAutopilotWorkspace(ctx, iniID)
		if err != nil || ws == nil {
			t.Fatalf("Ensure = %+v, %v", ws, err)
		}
		if ws.Branch != "idea/csv-export" {
			t.Fatalf("branch = %q, want the existing idea/csv-export, not a -2 from HEAD", ws.Branch)
		}
		if _, err := os.Stat(filepath.Join(ws.Path, "earlier.txt")); err != nil {
			t.Fatalf("the worktree does not carry the branch's earlier work: %v", err)
		}
		if got := gitOutTest(t, workspace, "branch", "--list", "idea/*"); strings.Contains(got, "-2") {
			t.Fatalf("an orphaning -2 branch was created: %s", got)
		}
	})

	t.Run("a branch checked out in the user's checkout starts a new branch from its tip", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		gitOutTest(t, workspace, "checkout", "-q", "-b", "idea/csv-export")
		if err := os.WriteFile(filepath.Join(workspace, "earlier.txt"), []byte("e"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutTest(t, workspace, "add", "earlier.txt")
		gitOutTest(t, workspace, "commit", "-q", "-m", "earlier work")
		if err := db.SetInitiativeGitBranch(ctx, iniID, "idea/csv-export", store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		ws, err := eng.EnsureAutopilotWorkspace(ctx, iniID)
		if err != nil || ws == nil {
			t.Fatalf("Ensure = %+v, %v", ws, err)
		}
		if ws.Branch != "idea/csv-export-2" {
			t.Fatalf("branch = %q, want idea/csv-export-2 (the original is checked out)", ws.Branch)
		}
		if _, err := os.Stat(filepath.Join(ws.Path, "earlier.txt")); err != nil {
			t.Fatalf("the new branch does not start from the original's tip: %v", err)
		}
		if ini, _ := db.GetInitiative(ctx, iniID); ini.GitBranch != "idea/csv-export-2" {
			t.Fatalf("initiative branch = %q", ini.GitBranch)
		}
	})

	t.Run("a worktree left by a crash is adopted", func(t *testing.T) {
		eng, db, iniID, workspace := autopilotFixture(t, autopilotOn())
		// Created, but the initiative was never told (a crash in between).
		left, err := git.AddReleaseWorktree(ctx, workspace, "CSV export", git.WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ws, err := eng.EnsureAutopilotWorkspace(ctx, iniID)
		if err != nil || ws == nil {
			t.Fatalf("Ensure = %+v, %v", ws, err)
		}
		if ws.Path != left.Dir || ws.Branch != left.Branch {
			t.Fatalf("workspace = %+v, want the left-over %s on %s adopted", ws, left.Dir, left.Branch)
		}
		if ini, _ := db.GetInitiative(ctx, iniID); ini.GitBranch != left.Branch {
			t.Fatalf("initiative branch = %q, want %q", ini.GitBranch, left.Branch)
		}
		// A worktree another initiative owns is not adopted.
		other := &domain.Initiative{Title: "CSV export", Description: "CSV export"}
		if err := db.CreateInitiative(ctx, other); err != nil {
			t.Fatal(err)
		}
		ws2, err := eng.EnsureAutopilotWorkspace(ctx, other.ID)
		if err != nil || ws2 == nil || ws2.Branch == left.Branch {
			t.Fatalf("second initiative workspace = %+v, %v; must not take the first one's branch", ws2, err)
		}
	})

	t.Run("a merged release continues on its branch", func(t *testing.T) {
		eng, _, iniID, _ := finishedRelease(t, autopilotOn())
		if out, err := eng.FinishAutopilot(ctx, iniID); err != nil || out == nil || !out.Merged {
			t.Fatalf("FinishAutopilot = %+v, %v", out, err)
		}
		ws, err := eng.EnsureAutopilotWorkspace(ctx, iniID)
		if err != nil || ws == nil || ws.Branch != "idea/csv-export" {
			t.Fatalf("Ensure after a merge = %+v, %v; want a worktree on the same branch", ws, err)
		}
		if _, err := eng.releaseRoot(iniID); err != nil {
			t.Fatal(err)
		}
	})
}

// TestReleaseApproveReaddsAMissingWorktree: a finished release whose worktree
// is gone (merge skipped, worktree removed by hand) is merged by
// `idea release approve`, which re-adds the worktree from idea/<slug> -- never
// from HEAD -- and then retries the merge.
func TestReleaseApproveReaddsAMissingWorktree(t *testing.T) {
	ctx := context.Background()
	eng, _, iniID, workspace := finishedRelease(t, autopilotOn())
	ini, err := eng.db.GetInitiative(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	branchTip := strings.TrimSpace(gitOutTest(t, workspace, "rev-parse", ini.GitBranch))
	gitOutTest(t, workspace, "worktree", "remove", "--force", filepath.Join(workspace, ".idea", "worktrees", "csv-export"))
	if _, err := eng.releaseRoot(iniID); !errors.Is(err, ErrReleaseWorktreeMissing) {
		t.Fatalf("releaseRoot = %v, want release worktree missing", err)
	}

	res, err := eng.ApproveRelease(ctx, iniID, false)
	if err != nil {
		t.Fatalf("ApproveRelease: %v", err)
	}
	if !res.Merged {
		t.Fatalf("ApproveRelease = %+v, want merged", res)
	}
	// The merge brought in the branch's own commits, not a fresh branch from HEAD.
	gitOutTest(t, workspace, "merge-base", "--is-ancestor", branchTip, "HEAD")
	if _, statErr := os.Stat(filepath.Join(workspace, "hello.txt")); statErr != nil {
		t.Fatalf("merged work missing from the checkout: %v", statErr)
	}
}
