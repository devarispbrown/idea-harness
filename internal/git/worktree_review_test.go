package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// slowMergeGit points BinPath at a wrapper that waits before running a merge,
// so a test can cancel its context while git is mid-merge.
//
// It returns a marker path the wrapper creates the moment a merge starts, so a
// test cancels exactly then rather than after a guessed delay.
func slowMergeGit(t *testing.T, delay string) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git binary not available")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "merge-started")
	script := "#!/bin/sh\ncase \" $* \" in *\" merge \"*) touch '" + marker + "'; sleep " + delay + " ;; esac\nexec " + real + " \"$@\"\n"
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := BinPath
	BinPath = path
	t.Cleanup(func() { BinPath = prev })
	return marker
}

// TestAutopilotMergeSurvivesCancel is review P2-1: cancelling the caller's
// context while git is merging must not leave the checkout mid-merge.
func TestAutopilotMergeSurvivesCancel(t *testing.T) {
	repo := releaseRepo(t)
	wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, wt.Dir, "shared.txt", "from the release\n")
	writeFile(t, repo, "shared.txt", "from main\n")
	gitOut(t, repo, "commit", "-q", "--no-verify", "-am", "main moves")
	head := gitOut(t, repo, "rev-parse", "HEAD")

	marker := slowMergeGit(t, "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			if _, err := os.Stat(marker); err == nil {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	res, err := MergeRelease(ctx, repo, wt.Branch, wt.StartBranch, "Merge")
	if err != nil || res.Merged || !strings.Contains(res.Skipped, "conflict") {
		t.Fatalf("result = %+v, err = %v; want the conflict skip even though the context was cancelled", res, err)
	}
	if ctx.Err() == nil {
		t.Fatal("the context was never cancelled; the test proved nothing")
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); err == nil {
		t.Fatal("the checkout was left mid-merge")
	}
	if gitOut(t, repo, "rev-parse", "HEAD") != head || gitOut(t, repo, "status", "--porcelain") != "" {
		t.Fatal("the checkout changed")
	}
}

// TestAutopilotCommitsAreUnsigned is review P2-2: with commit signing on and a
// gpg program that fails, harness commits and merges still succeed, and a merge
// that stops for a reason other than a conflict reports git's own message.
func TestAutopilotCommitsAreUnsigned(t *testing.T) {
	t.Run("commit and merge", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		gitOut(t, repo, "config", "commit.gpgsign", "true")
		gitOut(t, repo, "config", "tag.gpgsign", "true")
		gitOut(t, repo, "config", "gpg.program", "/usr/bin/false")
		commitInWorktree(t, wt.Dir, "feature.txt", "f\n")
		res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge")
		if err != nil || !res.Merged {
			t.Fatalf("result = %+v, err = %v; want merged despite failing signing", res, err)
		}
		if out := gitOut(t, repo, "log", "-1", "--pretty=%G?"); out != "N" {
			t.Fatalf("merge commit signature status = %q, want N (unsigned)", out)
		}
	})
	t.Run("a stop that is not a conflict reports the real message", func(t *testing.T) {
		repo := releaseRepo(t)
		wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, wt.Dir, "feature.txt", "f\n")
		// The merge itself is clean; creating its commit fails on identity.
		gitOut(t, repo, "config", "user.name", "")
		gitOut(t, repo, "config", "user.email", "")
		head := gitOut(t, repo, "rev-parse", "HEAD")
		res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge")
		if err == nil || res.Merged || res.Skipped != "" {
			t.Fatalf("result = %+v, err = %v; want an error, not a conflict skip", res, err)
		}
		if strings.Contains(err.Error(), "would conflict") || !strings.Contains(strings.ToLower(err.Error()), "ident") {
			t.Fatalf("error = %v, want git's own identity message", err)
		}
		if _, statErr := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); statErr == nil {
			t.Fatal("a merge was left in progress")
		}
		if gitOut(t, repo, "rev-parse", "HEAD") != head {
			t.Fatal("HEAD moved")
		}
	})
}
