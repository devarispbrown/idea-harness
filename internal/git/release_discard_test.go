package git

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// TestReleaseDiscardRefusesUnmerged: a release with commits that are not in the
// start branch is not discarded, and nothing is touched.
func TestReleaseDiscardRefusesUnmerged(t *testing.T) {
	repo := releaseRepo(t)
	wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, wt.Dir, "feature.txt", "feature\n")

	err = DiscardRelease(t.Context(), repo, wt.Dir, wt.Branch, wt.StartBranch)
	if !errors.Is(err, ErrReleaseNotMerged) {
		t.Fatalf("DiscardRelease = %v, want ErrReleaseNotMerged", err)
	}
	for _, want := range []string{wt.Branch, "main", "idea release approve"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if _, serr := os.Stat(wt.Dir); serr != nil {
		t.Fatalf("the worktree was removed by a refused discard: %v", serr)
	}
	if !BranchExists(t.Context(), repo, wt.Branch) {
		t.Fatal("the branch was deleted by a refused discard")
	}
}

// TestReleaseDiscardAfterMerge: once the branch is merged, discard removes the
// worktree (if it is still there) and the branch, without force.
func TestReleaseDiscardAfterMerge(t *testing.T) {
	for _, tc := range []struct {
		name          string
		removeFirst   bool // the auto-merge already removed the worktree
		wantRemoveDir bool
	}{
		{"worktree still there", false, true},
		{"worktree already removed by the merge", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := releaseRepo(t)
			wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			commitInWorktree(t, wt.Dir, "feature.txt", "feature\n")
			if res, err := MergeRelease(t.Context(), repo, wt.Branch, wt.StartBranch, "Merge"); err != nil || !res.Merged {
				t.Fatalf("merge = %+v, %v", res, err)
			}
			dir := wt.Dir
			if tc.removeFirst {
				if err := RemoveWorktree(t.Context(), repo, wt.Dir); err != nil {
					t.Fatal(err)
				}
				dir = ""
			}
			if err := DiscardRelease(t.Context(), repo, dir, wt.Branch, wt.StartBranch); err != nil {
				t.Fatal(err)
			}
			if BranchExists(t.Context(), repo, wt.Branch) {
				t.Fatal("the branch is still there")
			}
			if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
				t.Fatal("the worktree directory is still there")
			}
			// Merged work stays: it is in main.
			if _, err := os.Stat(repo + "/feature.txt"); err != nil {
				t.Fatalf("the merged file is gone: %v", err)
			}
			// Discarding again is not an error.
			if err := DiscardRelease(t.Context(), repo, "", wt.Branch, wt.StartBranch); err != nil {
				t.Fatalf("second discard: %v", err)
			}
		})
	}
}

// TestReleaseDiscardKeepsUncommittedWorktree: git's own refusal to remove a
// worktree with changes is not overridden.
func TestReleaseDiscardKeepsUncommittedWorktree(t *testing.T) {
	repo := releaseRepo(t)
	wt, err := AddReleaseWorktree(t.Context(), repo, "feature", WorktreeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing to merge: the branch is at the start, so it counts as merged.
	writeFile(t, wt.Dir, "shared.txt", "edited in the worktree\n")
	if err := DiscardRelease(t.Context(), repo, wt.Dir, wt.Branch, wt.StartBranch); err == nil {
		t.Fatal("discard removed a worktree with uncommitted changes")
	}
	if _, serr := os.Stat(wt.Dir); serr != nil {
		t.Fatalf("the worktree is gone: %v", serr)
	}
}
