package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ReleaseWorktreeDir is where autopilot's release worktrees live, relative to
// the project root: <root>/.idea/worktrees/<slug>.
const ReleaseWorktreeDir = ".idea/worktrees"

// startBranchKey is the per-branch git config variable that remembers which
// branch was checked out when a release worktree was created, so the merge at
// the end still knows where to land after a daemon restart. Git deletes the
// whole branch.<name> section when the branch is deleted, so it cannot leak.
const startBranchKey = "idea-start-branch"

// releaseKey marks a branch as an autopilot release branch, and mergedKey that
// it has been merged into its start branch (its worktree is then gone on
// purpose).
const (
	releaseKey = "idea-release"
	mergedKey  = "idea-merged"
)

// mergeTimeout bounds a merge, and the abort after it, that runs detached from
// the caller's cancellation.
const mergeTimeout = 2 * time.Minute

// ReleaseWorktree describes a release worktree created by AddReleaseWorktree.
type ReleaseWorktree struct {
	// Dir is the absolute worktree path (<root>/.idea/worktrees/<slug>).
	Dir string
	// Branch is idea/<slug>, the branch checked out in Dir.
	Branch string
	// StartBranch is the branch the project root had checked out when the
	// worktree was created; empty when HEAD was detached.
	StartBranch string
}

// IsRepository reports whether root is the top level of a git working tree.
func IsRepository(root string) bool { return isRepo(root) }

// HasCommits reports whether root's HEAD resolves to a commit. A repository
// with no commit yet has nothing for a worktree to start from.
func HasCommits(ctx context.Context, root string) bool {
	_, err := runGit(ctx, root, sanitizedEnv(), "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	return err == nil
}

// DirtyPaths lists the paths in root that are staged, modified or untracked.
// The harness's own control plane (.idea-harness/) and autopilot's worktree
// directory (.idea/) never count.
func DirtyPaths(ctx context.Context, root string) ([]string, error) {
	all, err := dirtyPathsOutside(ctx, root, nil)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, p := range all {
		if p == ".idea" || strings.HasPrefix(p, ".idea/") {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// WorktreeOptions steers AddReleaseWorktree.
type WorktreeOptions struct {
	// FromBranch, when it names an existing local branch (an initiative that
	// already has an idea/<slug> branch, for instance from
	// git.branch_per_initiative), makes the worktree continue that branch
	// instead of starting a new one from HEAD: on that branch itself when it is
	// free, otherwise (it is checked out somewhere, typically in the user's own
	// checkout) on a new branch started from its tip.
	FromBranch string
	// Claimed reports whether some initiative already owns a release branch.
	// An existing worktree on an unclaimed idea/<slug> branch (left by a
	// crash between creating it and recording it) is adopted, not duplicated.
	Claimed func(branch string) bool
}

// AddReleaseWorktree creates a worktree for one initiative's release at
// <repo>/.idea/worktrees/<slug>, on branch idea/<slug>. By default the branch
// is new and started from the repository's HEAD (not from the working tree:
// uncommitted changes are not in it); see WorktreeOptions for continuing an
// existing branch and for adopting a worktree a crash left behind. The slug
// comes from titleSeed; when the branch or the directory is already taken it
// gets a -2, -3, ... suffix. The directory is added to .git/info/exclude (a
// local file, never a tracked one) so the user's own `git status` stays clean.
//
// Repository hooks are disabled (`git worktree add` runs post-checkout) and
// signing is off.
func AddReleaseWorktree(ctx context.Context, repo, titleSeed string, opts WorktreeOptions) (ReleaseWorktree, error) {
	if !isRepo(repo) {
		return ReleaseWorktree{}, fmt.Errorf("git: %s is not a git repository", repo)
	}
	env := sanitizedEnv()
	start := CurrentBranch(ctx, repo)
	hasBranch := func(b string) (bool, error) {
		out, err := runGit(ctx, repo, env, "rev-parse", "--verify", "--quiet", "refs/heads/"+b)
		if err == nil {
			return true, nil
		}
		if !isExitCode(err, 1) {
			return false, fmt.Errorf("git: rev-parse --verify refs/heads/%s: %w: %s", b, err, strings.TrimSpace(out))
		}
		return false, nil
	}
	finish := func(dir, branch string) (ReleaseWorktree, error) {
		for _, kv := range [][2]string{{releaseKey, "true"}, {startBranchKey, start}} {
			if kv[1] == "" {
				continue
			}
			if out, err := runGit(ctx, repo, env, "config", "--local", "branch."+branch+"."+kv[0], kv[1]); err != nil {
				return ReleaseWorktree{}, fmt.Errorf("git: record %s: %w: %s", kv[0], err, strings.TrimSpace(out))
			}
		}
		_, _ = runGit(ctx, repo, env, "config", "--local", "--unset", "branch."+branch+"."+mergedKey)
		if st := ReleaseStartBranch(ctx, repo, branch); st != "" {
			start = st
		}
		return ReleaseWorktree{Dir: dir, Branch: branch, StartBranch: start}, nil
	}

	base := Slugify(titleSeed, 40)
	if slug, ok := strings.CutPrefix(opts.FromBranch, "idea/"); ok && slug != "" && !strings.ContainsAny(slug, `/\`) {
		base = slug
	}
	var name, branch, dir string
	for i := 1; ; i++ {
		if i > 1000 {
			return ReleaseWorktree{}, fmt.Errorf("git: could not find a free worktree name based on %q", base)
		}
		name = base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		branch = "idea/" + name
		dir = filepath.Join(repo, filepath.FromSlash(ReleaseWorktreeDir), name)
		exists, err := hasBranch(branch)
		if err != nil {
			return ReleaseWorktree{}, err
		}
		if _, statErr := os.Lstat(filepath.Join(dir, ".git")); statErr == nil && exists &&
			opts.Claimed != nil && !opts.Claimed(branch) && opts.FromBranch == "" {
			// A worktree on an unclaimed idea/<slug>: adopt it.
			return finish(dir, branch)
		}
		if _, statErr := os.Lstat(dir); statErr == nil {
			continue
		}
		if exists && opts.FromBranch != branch {
			continue
		}
		break
	}
	if err := excludeLocally(ctx, repo, "/.idea/"); err != nil {
		return ReleaseWorktree{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return ReleaseWorktree{}, fmt.Errorf("git: create %s: %w", filepath.Dir(dir), err)
	}
	hooks, err := os.MkdirTemp("", "idea-harness-git-hooks-")
	if err != nil {
		return ReleaseWorktree{}, fmt.Errorf("git: create hooks dir: %w", err)
	}
	defer os.RemoveAll(hooks)
	add := []string{"-c", "core.hooksPath=" + hooks, "-c", "commit.gpgsign=false", "worktree", "add", "-q"}
	switch {
	case opts.FromBranch != "" && branch == opts.FromBranch:
		// Continue the existing branch itself, unless it is checked out.
		if checkedOut(ctx, repo, branch) {
			// Fall through to a new branch from its tip, below.
			name2 := ""
			for i := 2; i <= 1000 && name2 == ""; i++ {
				cand := fmt.Sprintf("%s-%d", strings.TrimPrefix(branch, "idea/"), i)
				if ok, err := hasBranch("idea/" + cand); err != nil {
					return ReleaseWorktree{}, err
				} else if _, statErr := os.Lstat(filepath.Join(repo, filepath.FromSlash(ReleaseWorktreeDir), cand)); !ok && statErr != nil {
					name2 = cand
				}
			}
			if name2 == "" {
				return ReleaseWorktree{}, fmt.Errorf("git: could not find a free branch name based on %q", branch)
			}
			dir = filepath.Join(repo, filepath.FromSlash(ReleaseWorktreeDir), name2)
			add = append(add, "-b", "idea/"+name2, dir, opts.FromBranch)
			branch = "idea/" + name2
		} else {
			add = append(add, dir, branch)
		}
	case opts.FromBranch != "":
		add = append(add, "-b", branch, dir, opts.FromBranch)
	default:
		add = append(add, "-b", branch, dir, "HEAD")
	}
	if out, err := runGit(ctx, repo, env, add...); err != nil {
		return ReleaseWorktree{}, fmt.Errorf("git: worktree add: %w: %s", err, strings.TrimSpace(out))
	}
	return finish(dir, branch)
}

// checkedOut reports whether branch is checked out in any worktree of repo.
func checkedOut(ctx context.Context, repo, branch string) bool {
	out, err := runGit(ctx, repo, sanitizedEnv(), "worktree", "list", "--porcelain")
	if err != nil {
		return true // cannot tell: do not reuse the branch name
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "branch refs/heads/"+branch {
			return true
		}
	}
	return false
}

// ReleaseBranchStatus reports whether branch is an autopilot release branch
// (one AddReleaseWorktree created or continued) and whether it has been
// merged into its start branch, which removes its worktree on purpose.
func ReleaseBranchStatus(ctx context.Context, repo, branch string) (release, merged bool) {
	get := func(key string) bool {
		out, err := runGit(ctx, repo, sanitizedEnv(), "config", "--local", "--get", "branch."+branch+"."+key)
		return err == nil && strings.TrimSpace(out) == "true"
	}
	return get(releaseKey), get(mergedKey)
}

// MarkReleaseMerged records that branch has been merged and its worktree
// removed, so a missing worktree is expected rather than an error.
func MarkReleaseMerged(ctx context.Context, repo, branch string) error {
	if out, err := runGit(ctx, repo, sanitizedEnv(), "config", "--local", "branch."+branch+"."+mergedKey, "true"); err != nil {
		return fmt.Errorf("git: record merged: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// ReleaseStartBranch returns the branch recorded for a release branch when its
// worktree was created, or "" when none was (a detached HEAD, or a branch this
// package did not create).
func ReleaseStartBranch(ctx context.Context, repo, branch string) string {
	out, err := runGit(ctx, repo, sanitizedEnv(), "config", "--local", "--get", "branch."+branch+"."+startBranchKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// excludeLocally appends pattern to the repository's .git/info/exclude when it
// is not already there.
func excludeLocally(ctx context.Context, repo, pattern string) error {
	out, err := runGit(ctx, repo, sanitizedEnv(), "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return fmt.Errorf("git: rev-parse --git-path info/exclude: %w: %s", err, strings.TrimSpace(out))
	}
	path := strings.TrimSpace(out)
	if !filepath.IsAbs(path) {
		path = filepath.Join(repo, path)
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("git: read %s: %w", path, err)
	}
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == pattern {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("git: create %s: %w", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("git: open %s: %w", path, err)
	}
	defer f.Close()
	prefix := ""
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + "# idea-harness autopilot release worktrees\n" + pattern + "\n")
	return err
}

// MergeResult is what MergeRelease did. Exactly one of Merged and Skipped is
// meaningful: a skipped merge changed nothing in the checkout.
type MergeResult struct {
	Merged bool
	// SHA is the merge commit when Merged.
	SHA string
	// Skipped says why the merge did not happen, in a sentence a person can act
	// on. Empty when Merged.
	Skipped string
}

// MergeRelease merges branch into root's checked-out branch with --no-ff,
// provided that branch is into (the branch that was checked out when the
// release started). It never forces, stashes, resets or checks anything out:
// whenever it cannot merge cleanly it leaves the checkout exactly as it found
// it and returns a Skipped reason instead.
//
//   - into == "": the release started on a detached HEAD, so there is nothing
//     to merge into.
//   - the checkout moved to another branch, or has a merge, rebase or
//     cherry-pick in progress, or has staged changes: skipped.
//   - the merge conflicts: the merge is aborted (`git merge --abort`, which
//     restores the checkout to its pre-merge state) and skipped.
//   - git refuses because uncommitted changes would be overwritten: skipped.
//
// Repository hooks are disabled, as for every other git write this package
// makes. Any other git failure is returned as an error.
func MergeRelease(ctx context.Context, root, branch, into, message string) (MergeResult, error) {
	if !isRepo(root) {
		return MergeResult{Skipped: "the project is not a git repository"}, nil
	}
	if into == "" {
		return MergeResult{Skipped: "the release started on a detached HEAD, so there is no branch to merge into"}, nil
	}
	if cur := CurrentBranch(ctx, root); cur != into {
		now := "a detached HEAD"
		if cur != "" {
			now = "branch " + cur
		}
		return MergeResult{Skipped: fmt.Sprintf("your checkout is on %s now, not %s, where the release started", now, into)}, nil
	}
	if reason, err := PreCommitGuardReason(ctx, root); err != nil {
		return MergeResult{}, err
	} else if reason != "" {
		return MergeResult{Skipped: "your checkout is not in a state to merge: " + reason}, nil
	}
	env := sanitizedEnv()
	// Staged changes would be folded into the merge commit; leave them alone.
	diff := exec.CommandContext(ctx, BinPath, "diff", "--cached", "--quiet")
	diff.Dir, diff.Env = root, env
	if err := diff.Run(); err != nil {
		if !isExitCode(err, 1) {
			return MergeResult{}, fmt.Errorf("git: diff --cached: %w", err)
		}
		return MergeResult{Skipped: "your checkout has staged changes that a merge commit would sweep in"}, nil
	}
	hooks, err := os.MkdirTemp("", "idea-harness-git-hooks-")
	if err != nil {
		return MergeResult{}, fmt.Errorf("git: create hooks dir: %w", err)
	}
	defer os.RemoveAll(hooks)

	// From here the checkout is changing: the merge, the look for MERGE_HEAD and
	// any abort run to completion even if the caller's context is cancelled, so
	// a cancelled request can never leave the user's checkout mid-merge.
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mergeTimeout)
	defer cancel()
	out, mergeErr := runGit(mctx, root, env, "-c", "core.hooksPath="+hooks, "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
		"merge", "--no-ff", "--no-edit", "-m", message, branch)
	if mergeErr != nil {
		// MERGE_HEAD exists when git started the merge and stopped: on
		// conflicts, or on something else (the commit step failing).
		if _, headErr := runGit(mctx, root, env, "rev-parse", "-q", "--verify", "MERGE_HEAD"); headErr == nil {
			unmerged, _ := runGit(mctx, root, env, "diff", "--name-only", "--diff-filter=U")
			if abortOut, abortErr := runGit(mctx, root, env, "merge", "--abort"); abortErr != nil {
				return MergeResult{}, fmt.Errorf("git: merge stopped and `git merge --abort` failed: %w: %s", abortErr, strings.TrimSpace(abortOut))
			}
			if strings.TrimSpace(unmerged) != "" {
				return MergeResult{Skipped: fmt.Sprintf("merging %s into %s would conflict", branch, into)}, nil
			}
			return MergeResult{}, fmt.Errorf("git: merge %s stopped without a conflict (aborted, checkout restored): %w: %s", branch, mergeErr, strings.TrimSpace(out))
		}
		lower := strings.ToLower(out)
		if strings.Contains(lower, "would be overwritten") || strings.Contains(lower, "commit your changes or stash") || strings.Contains(lower, "uncommitted") {
			return MergeResult{Skipped: "git refused the merge because of uncommitted changes in your checkout: " + firstLine(out)}, nil
		}
		return MergeResult{}, fmt.Errorf("git: merge %s: %w: %s", branch, mergeErr, strings.TrimSpace(out))
	}
	sha, _, err := revParse(ctx, root, "HEAD")
	if err != nil {
		return MergeResult{}, fmt.Errorf("git: rev-parse HEAD: %w", err)
	}
	return MergeResult{Merged: true, SHA: sha}, nil
}

// RemoveWorktree removes the worktree at dir without --force. Git refuses when
// the worktree holds changes that are not committed, and that refusal is
// returned: those files are the only copy, so they are never deleted. The
// harness's own scratch directory is cleared first, since it is never meant
// to be kept.
func RemoveWorktree(ctx context.Context, root, dir string) error {
	_ = os.RemoveAll(filepath.Join(dir, ".idea-harness", "tmp"))
	if out, err := runGit(ctx, root, sanitizedEnv(), "worktree", "remove", dir); err != nil {
		return fmt.Errorf("git: worktree remove: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// BranchExists reports whether a local branch of that name exists.
func BranchExists(ctx context.Context, root, branch string) bool {
	_, err := runGit(ctx, root, sanitizedEnv(), "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// TrackedChanges lists the tracked files in root that differ from HEAD,
// staged or not. Untracked files are not listed.
func TrackedChanges(ctx context.Context, root string) ([]string, error) {
	out, err := runGit(ctx, root, sanitizedEnv(), "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err != nil {
		return nil, fmt.Errorf("git: status: %w: %s", err, strings.TrimSpace(out))
	}
	var paths []string
	fields := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		if f[0] == 'R' || f[0] == 'C' {
			i++
		}
		if p := f[3:]; !isHarnessControlPlanePath(p) {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// IsAncestor reports whether ancestor is reachable from descendant in root's
// repository, i.e. whether merging ancestor into descendant would add nothing.
func IsAncestor(ctx context.Context, root, ancestor, descendant string) bool {
	_, err := runGit(ctx, root, sanitizedEnv(), "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
