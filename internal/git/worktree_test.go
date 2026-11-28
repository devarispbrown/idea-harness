package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// releaseRepo is a repository on branch main with one commit holding
// shared.txt, plus a pre-commit hook that fails, so any git write that does
// not disable hooks fails loudly.
func releaseRepo(t *testing.T) string {
	t.Helper()
	gitAvailable(t)
	dir := t.TempDir()
	gitOut(t, dir, "init", "-q", "-b", "main")
	gitOut(t, dir, "config", "user.name", "test")
	gitOut(t, dir, "config", "user.email", "t@example.com")
	writeFile(t, dir, "shared.txt", "base\n")
	gitOut(t, dir, "add", "shared.txt")
	gitOut(t, dir, "commit", "-q", "-m", "base")
	hook := "#!/bin/sh\necho hook ran >&2\nexit 1\n"
	for _, name := range []string{"pre-commit", "pre-merge-commit", "post-checkout", "commit-msg"} {
		p := filepath.Join(dir, ".git", "hooks", name)
		if err := os.WriteFile(p, []byte(hook), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// commitInWorktree writes name in the release worktree and commits it with
// the harness's own Commit (hooks disabled), as an applied change set would.
func commitInWorktree(t *testing.T, dir, name, content string) {
	t.Helper()
	writeFile(t, dir, name, content)
	sha, err := Commit(t.Context(), dir, []string{name}, "TASK-1: "+name+" [REQ-1] (CHG-1)")
	if err != nil || sha == "" {
		t.Fatalf("commit in worktree: sha=%q err=%v", sha, err)
	}
}

func TestAutopilotWorktreeAddAndClean(t *testing.T) {
	repo := releaseRepo(t)
	// Uncommitted work in the checkout must not be in the branch.
	writeFile(t, repo, "shared.txt", "base\nuncommitted\n")
	writeFile(t, repo, "scratch.txt", "x")

	wt, err := AddReleaseWorktree(t.Context(), repo, "CSV export for invoices", WorktreeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(repo, ".idea", "worktrees", "csv-export-for-invoices"); wt.Dir != want {
		t.Fatalf("Dir = %q, want %q", wt.Dir, want)
	}
	if wt.Branch != "idea/csv-export-for-invoices" || wt.StartBranch != "main" {
		t.Fatalf("worktree = %+v", wt)
	}
	if got := gitOut(t, wt.Dir, "symbolic-ref", "--short", "HEAD"); got != wt.Branch {
		t.Fatalf("worktree HEAD = %q", got)
	}
	data, err := os.ReadFile(filepath.Join(wt.Dir, "shared.txt"))
	if err != nil || string(data) != "base\n" {
		t.Fatalf("worktree shared.txt = %q, %v: it must start from HEAD, not the working tree", data, err)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "scratch.txt")); err == nil {
		t.Fatal("an untracked file leaked into the worktree")
	}
	// The user's checkout is untouched, and .idea/ does not show in its status.
	if got := gitOut(t, repo, "symbolic-ref", "--short", "HEAD"); got != "main" {
		t.Fatalf("checkout moved to %q", got)
	}
	if status := gitOut(t, repo, "status", "--porcelain"); strings.Contains(status, ".idea") {
		t.Fatalf("status shows the worktree directory:\n%s", status)
	}
	dirty, err := DirtyPaths(t.Context(), repo)
	if err != nil || strings.Join(dirty, ",") != "scratch.txt,shared.txt" && strings.Join(dirty, ",") != "shared.txt,scratch.txt" {
		t.Fatalf("DirtyPaths = %v, %v", dirty, err)
	}
	if got := ReleaseStartBranch(t.Context(), repo, wt.Branch); got != "main" {
		t.Fatalf("ReleaseStartBranch = %q", got)
	}
	// A second release with the same title gets its own branch and directory.
	wt2, err := AddReleaseWorktree(t.Context(), repo, "CSV export for invoices", WorktreeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if wt2.Branch != "idea/csv-export-for-invoices-2" || wt2.Dir == wt.Dir {
		t.Fatalf("second worktree = %+v", wt2)
	}
}

func TestAutopilotAutoMergeSucceeds(t *testing.T) {
	repo := releaseRepo(t)
	wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, wt.Dir, "feature.txt", "feature\n")
	// An unrelated, uncommitted edit in the user's checkout rides through the
	// merge untouched.
	writeFile(t, repo, "notes.txt", "mine")

	res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge "+wt.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || res.SHA == "" || res.Skipped != "" {
		t.Fatalf("result = %+v, want merged", res)
	}
	if parents := strings.Fields(gitOut(t, repo, "log", "-1", "--pretty=%P")); len(parents) != 2 {
		t.Fatalf("HEAD has %d parents, want a --no-ff merge commit", len(parents))
	}
	if _, err := os.Stat(filepath.Join(repo, "feature.txt")); err != nil {
		t.Fatalf("merged file missing: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "notes.txt")); string(b) != "mine" {
		t.Fatal("the user's uncommitted file was disturbed")
	}
	if err := RemoveWorktree(t.Context(), repo, wt.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Fatal("worktree directory still exists")
	}
	if gitOut(t, repo, "branch", "--list", wt.Branch) == "" {
		t.Fatal("the release branch must be kept")
	}
}

func TestAutopilotAutoMergeSkips(t *testing.T) {
	t.Run("conflict", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, wt.Dir, "shared.txt", "from the release\n")
		writeFile(t, repo, "shared.txt", "from main\n")
		gitOut(t, repo, "commit", "-q", "--no-verify", "-am", "main moves")
		before := gitOut(t, repo, "rev-parse", "HEAD")

		res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge")
		if err != nil {
			t.Fatal(err)
		}
		if res.Merged || !strings.Contains(res.Skipped, "conflict") {
			t.Fatalf("result = %+v, want a skip naming the conflict", res)
		}
		if gitOut(t, repo, "rev-parse", "HEAD") != before || gitOut(t, repo, "status", "--porcelain") != "" {
			t.Fatal("a conflicting merge must leave the checkout exactly as it was")
		}
		if _, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); err == nil {
			t.Fatal("MERGE_HEAD left behind")
		}
	})
	t.Run("uncommitted change git refuses over", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, wt.Dir, "shared.txt", "from the release\n")
		// main must move too, or git fast-forward-checks differently; the
		// uncommitted edit is to the very file the merge rewrites.
		writeFile(t, repo, "other.txt", "o")
		gitOut(t, repo, "add", "other.txt")
		gitOut(t, repo, "commit", "-q", "--no-verify", "-m", "main moves")
		writeFile(t, repo, "shared.txt", "my uncommitted edit\n")

		res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge")
		if err != nil {
			t.Fatal(err)
		}
		if res.Merged || !strings.Contains(res.Skipped, "uncommitted") {
			t.Fatalf("result = %+v, want a skip naming uncommitted changes", res)
		}
		if b, _ := os.ReadFile(filepath.Join(repo, "shared.txt")); string(b) != "my uncommitted edit\n" {
			t.Fatalf("the user's edit was lost: %q", b)
		}
	})
	t.Run("staged change", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, wt.Dir, "feature.txt", "f")
		writeFile(t, repo, "staged.txt", "s")
		gitOut(t, repo, "add", "staged.txt")
		res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge")
		if err != nil || res.Merged || res.Skipped == "" {
			t.Fatalf("result = %+v, err = %v, want a skip", res, err)
		}
	})
	t.Run("checkout moved off the starting branch", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, wt.Dir, "feature.txt", "f")
		gitOut(t, repo, "-c", "core.hooksPath=/dev/null", "checkout", "-q", "-b", "elsewhere")
		res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge")
		if err != nil || res.Merged || !strings.Contains(res.Skipped, "elsewhere") {
			t.Fatalf("result = %+v, err = %v, want a skip naming the branch", res, err)
		}
	})
	t.Run("detached start", func(t *testing.T) {
		repo := releaseRepo(t)
		res, err := MergeRelease(t.Context(), repo, "idea/x", "", "Merge")
		if err != nil || res.Merged || res.Skipped == "" {
			t.Fatalf("result = %+v, err = %v, want a skip", res, err)
		}
	})
	t.Run("worktree with uncommitted files is not removed", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, wt.Dir, "only-copy.txt", "precious")
		if err := RemoveWorktree(t.Context(), repo, wt.Dir); err == nil {
			t.Fatal("RemoveWorktree must refuse a worktree holding uncommitted files")
		}
		if _, err := os.Stat(filepath.Join(wt.Dir, "only-copy.txt")); err != nil {
			t.Fatalf("file was deleted: %v", err)
		}
	})
}
