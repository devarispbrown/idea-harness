package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrReleaseNotMerged is returned, wrapped, by DiscardRelease when the release
// branch holds commits that are not in the branch it started from. Deleting it
// would lose them, so nothing is removed.
var ErrReleaseNotMerged = errors.New("git: the release branch is not merged")

// DiscardRelease removes a release's worktree (when dir is not empty) and
// deletes its branch, without force anywhere:
//
//   - the branch must already be merged into into (the branch that was checked
//     out when the release started; HEAD when that is empty). When it is not,
//     nothing is touched and the error wraps ErrReleaseNotMerged and says what
//     to do instead;
//   - the worktree is removed with `git worktree remove` (no --force), which
//     refuses a worktree with uncommitted changes;
//   - the branch is deleted with `git branch -d`, which refuses a branch git
//     does not see as merged into your current branch.
//
// A branch that is already gone is not an error: the release is discarded.
func DiscardRelease(ctx context.Context, root, dir, branch, into string) error {
	if !BranchExists(ctx, root, branch) {
		if dir != "" {
			if err := RemoveWorktree(ctx, root, dir); err != nil {
				return err
			}
		}
		return nil
	}
	target := into
	if target == "" {
		target = "HEAD"
	}
	if !IsAncestor(ctx, root, branch, target) {
		where := "the branch it started from"
		if into != "" {
			where = into
		}
		return fmt.Errorf("%w: %s has commits that are not in %s, so discarding it would lose them. "+
			"Merge it (`idea release approve`), open a pull request (`idea release approve --pr`), "+
			"or delete it yourself with `git branch -D %s` if you really want them gone",
			ErrReleaseNotMerged, branch, where, branch)
	}
	if dir != "" {
		if err := RemoveWorktree(ctx, root, dir); err != nil {
			return err
		}
	}
	if out, err := runGit(ctx, root, sanitizedEnv(), "branch", "-d", branch); err != nil {
		return fmt.Errorf("git: branch -d %s: git refused (it is merged into %s, but not into the branch you have checked out now): %s",
			branch, target, strings.TrimSpace(out))
	}
	// `git branch -d` drops the branch's config section; this is for the case
	// where a stale one is left behind.
	_, _ = runGit(ctx, root, sanitizedEnv(), "config", "--local", "--remove-section", "branch."+branch)
	return nil
}
