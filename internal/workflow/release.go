package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// autopilotEvent is the journal event type for release-worktree steps.
const autopilotEvent = "initiative.autopilot"

// releaseState remembers, per initiative, the directory that is its workspace:
// its release worktree, or "" for the project root. Nothing here is the
// source of truth. The worktree is found again from the initiative's recorded
// branch (idea/<slug> -> <root>/.idea/worktrees/<slug>) after a restart.
type releaseState struct {
	// mu guards roots, and is held while a worktree is created so two tasks of
	// one wave cannot each create one.
	mu    sync.Mutex
	roots map[string]string
}

// ReleaseWorkspace describes the worktree an autopilot initiative works in.
type ReleaseWorkspace struct {
	// Path is the worktree directory: the initiative's workspace root.
	Path string
	// Branch is idea/<slug>, checked out in Path.
	Branch string
	// StartBranch is the branch the project's own checkout was on when the
	// worktree was created; the release merges back into it. Empty when that
	// checkout had a detached HEAD.
	StartBranch string
	// Created is true on the call that created the worktree.
	Created bool
	// Warnings are things the user should know, such as uncommitted work in
	// their checkout that is not in the branch. They never block the run.
	Warnings []string
}

// rootFor is the workspace root for one initiative, and the only place that
// decides it: the initiative's release worktree when it has one, otherwise
// the project root (e.workspaceRoot). Every operation that reads or writes the
// workspace on an initiative's behalf (seeding, check detection, the stale-base
// check and apply, revert, commits, the product graph) goes through it, so
// autopilot never touches the user's own checkout.
func (e *Engine) rootFor(initiativeID string) string {
	if e.workspaceRoot == "" || initiativeID == "" {
		return e.workspaceRoot
	}
	e.release.mu.Lock()
	defer e.release.mu.Unlock()
	return e.rootForLocked(initiativeID)
}

func (e *Engine) rootForLocked(initiativeID string) string {
	if dir, ok := e.release.roots[initiativeID]; ok {
		if dir != "" {
			return dir
		}
		return e.workspaceRoot
	}
	ini, err := e.db.GetInitiative(context.Background(), initiativeID)
	if err != nil {
		return e.workspaceRoot // not cached: look again next time
	}
	dir := e.releaseDirFor(ini.GitBranch)
	e.setRootLocked(initiativeID, dir)
	if dir != "" {
		return dir
	}
	return e.workspaceRoot
}

func (e *Engine) setRootLocked(initiativeID, dir string) {
	if e.release.roots == nil {
		e.release.roots = map[string]string{}
	}
	e.release.roots[initiativeID] = dir
}

// releaseDirFor maps a release branch to its worktree directory, or "" when
// branch is not an idea/<slug> branch or no worktree exists for it.
func (e *Engine) releaseDirFor(branch string) string {
	slug, ok := strings.CutPrefix(branch, "idea/")
	if !ok || slug == "" || strings.ContainsAny(slug, `/\`) || strings.Contains(slug, "..") {
		return ""
	}
	dir := filepath.Join(e.workspaceRoot, filepath.FromSlash(git.ReleaseWorktreeDir), slug)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	return dir
}

// hasReleaseWorktree reports whether initiativeID works in a release worktree.
func (e *Engine) hasReleaseWorktree(initiativeID string) bool {
	return e.workspaceRoot != "" && e.rootFor(initiativeID) != e.workspaceRoot
}

// commitRoot is where an applied change set is committed. With autopilot on
// and no release worktree there is nowhere safe to commit: autopilot never
// commits in the user's own checkout, so the warning says so and the apply
// still succeeds, as for any other commit refusal.
func (e *Engine) commitRoot(initiativeID string) (root string, inRelease bool, warning string) {
	root = e.rootFor(initiativeID)
	inRelease = e.workspaceRoot != "" && root != e.workspaceRoot
	if !inRelease && e.cfg.Autopilot.Enabled {
		return root, false, "not committed: autopilot never commits in your own checkout, and this initiative has no release worktree"
	}
	return root, inRelease, ""
}

// EnsureAutopilotWorkspace gives an autopilot initiative its release
// worktree, creating it on first use: <root>/.idea/worktrees/<slug> on branch
// idea/<slug>, started from HEAD. It is called where execution of an
// initiative first starts, is safe to call again (and concurrently), and
// returns the existing worktree on later calls.
//
// It returns (nil, nil) when autopilot is off and the initiative has no
// worktree, and when the initiative is already mid-run in the user's checkout
// (it has applied change sets that were never committed), where moving it
// would strand them.
//
// Refused with an error: a project that is not a git repository (or has no
// commit yet). A dirty checkout is not refused: the warning lists the paths
// and says they are not in the branch.
//
// The worktree starts from HEAD, so ignored dependencies (node_modules, a
// virtualenv) are not in it; verify.setup.prepare installs them.
func (e *Engine) EnsureAutopilotWorkspace(ctx context.Context, initiativeID string) (*ReleaseWorkspace, error) {
	if e.workspaceRoot == "" {
		if e.cfg.Autopilot.Enabled {
			return nil, errors.New("workflow: autopilot needs a project workspace, and none is configured")
		}
		return nil, nil
	}
	e.release.mu.Lock()
	defer e.release.mu.Unlock()

	if dir := e.rootForLockedDir(initiativeID); dir != "" {
		ini, err := e.db.GetInitiative(ctx, initiativeID)
		if err != nil {
			return nil, err
		}
		return &ReleaseWorkspace{Path: dir, Branch: ini.GitBranch, StartBranch: git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch)}, nil
	}
	if !e.cfg.Autopilot.Enabled {
		return nil, nil
	}
	if !git.IsRepository(e.workspaceRoot) {
		return nil, fmt.Errorf("workflow: autopilot needs a git repository, and %s is not the top level of one; run `git init` and make a first commit, or set autopilot.enabled to false in harness.yaml", e.workspaceRoot)
	}
	if !git.HasCommits(ctx, e.workspaceRoot) {
		return nil, fmt.Errorf("workflow: autopilot starts its branch from HEAD, and %s has no commit yet; make a first commit, or set autopilot.enabled to false in harness.yaml", e.workspaceRoot)
	}
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if uncommitted, err := e.hasUncommittedApplied(ctx, initiativeID); err != nil {
		return nil, err
	} else if uncommitted {
		if e.log != nil {
			e.log.Warn("autopilot: not moving a run that already applied uncommitted change sets in your checkout into a worktree", "initiative", initiativeID)
		}
		return nil, nil
	}

	var warnings []string
	if dirty, err := git.DirtyPaths(ctx, e.workspaceRoot); err != nil {
		return nil, fmt.Errorf("workflow: look for uncommitted changes: %w", err)
	} else if len(dirty) > 0 {
		warnings = append(warnings, dirtyWarning(dirty))
	}
	seed := ini.ShortTitle
	if seed == "" {
		seed = ini.Title
	}
	wt, err := git.AddReleaseWorktree(ctx, e.workspaceRoot, seed)
	if err != nil {
		return nil, fmt.Errorf("workflow: create the release worktree: %w", err)
	}
	if err := e.db.SetInitiativeGitBranch(ctx, initiativeID, wt.Branch, store.ActorOrchestrator); err != nil {
		_ = git.RemoveWorktree(ctx, e.workspaceRoot, wt.Dir)
		return nil, fmt.Errorf("workflow: record the release branch: %w", err)
	}
	e.setRootLocked(initiativeID, wt.Dir)

	op := fmt.Sprintf("release worktree created: %s on %s, from %s", relTo(e.workspaceRoot, wt.Dir), wt.Branch, orDetached(wt.StartBranch))
	for _, w := range warnings {
		op += "; warning: " + w
		if e.log != nil {
			e.log.Warn("autopilot: "+w, "initiative", initiativeID)
		}
	}
	e.recordAutopilot(ctx, initiativeID, op)
	return &ReleaseWorkspace{Path: wt.Dir, Branch: wt.Branch, StartBranch: wt.StartBranch, Created: true, Warnings: warnings}, nil
}

// rootForLockedDir is rootForLocked without the project-root fallback: the
// release worktree directory, or "".
func (e *Engine) rootForLockedDir(initiativeID string) string {
	if dir := e.rootForLocked(initiativeID); dir != e.workspaceRoot {
		return dir
	}
	return ""
}

// hasUncommittedApplied reports whether any applied change set of the
// initiative was never committed, so its files sit in the user's checkout.
func (e *Engine) hasUncommittedApplied(ctx context.Context, initiativeID string) (bool, error) {
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return false, err
	}
	for _, cs := range sets {
		if cs.Status == domain.ChangeSetApplied && cs.GitCommitSHA == "" {
			return true, nil
		}
	}
	return false, nil
}

func dirtyWarning(dirty []string) string {
	shown := dirty
	more := ""
	if len(shown) > 8 {
		more = fmt.Sprintf(" (and %d more)", len(shown)-8)
		shown = shown[:8]
	}
	return fmt.Sprintf("your checkout has %d uncommitted path(s): %s%s. They are not in the autopilot branch, which starts from HEAD", len(dirty), strings.Join(shown, ", "), more)
}

func relTo(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

func orDetached(branch string) string {
	if branch == "" {
		return "a detached HEAD"
	}
	return branch
}

// recordAutopilot journals a release step. Best effort: a journal failure
// must not fail the step it describes.
func (e *Engine) recordAutopilot(ctx context.Context, initiativeID, operation string) {
	err := e.db.ApplyNoop(context.WithoutCancel(ctx), store.Event{
		AggregateType: "initiative",
		AggregateID:   initiativeID,
		Actor:         store.ActorOrchestrator,
		EventType:     autopilotEvent,
		Operation:     operation,
	})
	if err != nil && e.log != nil {
		e.log.Warn("could not record an autopilot event", "initiative", initiativeID, "err", err)
	}
}

// ReleaseOutcome is what happened to a finished release's branch.
type ReleaseOutcome struct {
	Branch      string
	StartBranch string
	// Merged is true when the branch is in StartBranch, either merged now or
	// found already merged.
	Merged   bool
	MergeSHA string
	// Skipped says why the branch was not merged, for the run report. The
	// commits stay on Branch; nothing in the user's checkout was changed.
	Skipped string
	// WorktreeRemoved is true when the release worktree is gone (the branch
	// is always kept).
	WorktreeRemoved bool
	// Warning is a problem after a successful merge, such as a worktree that
	// could not be removed.
	Warning string
}

// FinishAutopilot is called when an initiative reaches done. For an autopilot
// initiative it merges idea/<slug> into the branch that was checked out at
// start (--no-ff), then removes the worktree and keeps the branch, when
// autopilot.auto_merge is on, release_gate is off, and no task is parked. In
// every other case it records why and leaves the branch for
// RetryAutopilotMerge (which `idea release approve` calls). It returns
// (nil, nil) for an initiative with no release worktree or one that is not
// complete.
//
// It never forces, stashes or resets anything in the user's checkout.
func (e *Engine) FinishAutopilot(ctx context.Context, initiativeID string) (*ReleaseOutcome, error) {
	return e.finishRelease(ctx, initiativeID, false)
}

// RetryAutopilotMerge merges a release whose automatic merge was skipped, or
// finishes removing the worktree of one that merged. It is what an explicit
// release approval calls, so it ignores auto_merge, release_gate and parked
// tasks; the merge itself refuses, as ever, on a conflict or on uncommitted
// changes that git will not merge over.
func (e *Engine) RetryAutopilotMerge(ctx context.Context, initiativeID string) (*ReleaseOutcome, error) {
	out, err := e.finishRelease(ctx, initiativeID, true)
	if err == nil && out == nil {
		return nil, fmt.Errorf("workflow: initiative %s has no release worktree to merge (already merged, or autopilot never ran on it)", initiativeID)
	}
	return out, err
}

func (e *Engine) finishRelease(ctx context.Context, initiativeID string, explicit bool) (*ReleaseOutcome, error) {
	if !e.hasReleaseWorktree(initiativeID) {
		return nil, nil
	}
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if !explicit && ini.Status != domain.InitiativeComplete {
		return nil, nil
	}
	e.mu.Lock() // no apply may write while the branch is being merged
	defer e.mu.Unlock()

	dir := e.rootFor(initiativeID)
	out := &ReleaseOutcome{Branch: ini.GitBranch, StartBranch: git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch)}
	if !explicit {
		skip := ""
		switch parked, err := e.parkedTasks(ctx, initiativeID); {
		case err != nil:
			return nil, err
		case !e.cfg.Autopilot.AutoMergeEnabled():
			skip = "autopilot.auto_merge is off"
		case e.cfg.Autopilot.ReleaseGate:
			skip = "autopilot.release_gate is on, so the release waits for approval"
		case len(parked) > 0:
			skip = fmt.Sprintf("%d task(s) are parked: %s", len(parked), strings.Join(parked, ", "))
		}
		if skip != "" {
			out.Skipped = skip
			e.recordAutopilot(ctx, initiativeID, "merge skipped: "+skip+"; the commits stay on "+out.Branch)
			return out, nil
		}
	}

	if e.alreadyMerged(ctx, out) {
		out.Merged = true
	} else {
		title := ini.ShortTitle
		if title == "" {
			title = ini.Title
		}
		msg := fmt.Sprintf("Merge %s: %s", out.Branch, sanitizeCommitTitle(title))
		res, err := git.MergeRelease(ctx, e.workspaceRoot, out.Branch, out.StartBranch, msg)
		if err != nil {
			e.recordAutopilot(ctx, initiativeID, "merge failed: "+err.Error())
			return nil, fmt.Errorf("workflow: merge %s: %w", out.Branch, err)
		}
		if !res.Merged {
			out.Skipped = res.Skipped
			e.recordAutopilot(ctx, initiativeID, "merge skipped: "+res.Skipped+"; the commits stay on "+out.Branch)
			return out, nil
		}
		out.Merged, out.MergeSHA = true, res.SHA
	}

	if err := git.RemoveWorktree(ctx, e.workspaceRoot, dir); err != nil {
		out.Warning = "merged, but the worktree was kept: " + err.Error()
	} else {
		out.WorktreeRemoved = true
		e.release.mu.Lock()
		e.setRootLocked(initiativeID, "")
		e.release.mu.Unlock()
	}
	op := fmt.Sprintf("%s is already in %s", out.Branch, out.StartBranch)
	if out.MergeSHA != "" {
		op = fmt.Sprintf("merged %s into %s (%s)", out.Branch, out.StartBranch, out.MergeSHA)
	}
	if out.Warning != "" {
		op += "; " + out.Warning
	}
	e.recordAutopilot(ctx, initiativeID, op)
	return out, nil
}

// alreadyMerged reports whether the release branch is already part of the
// user's checkout (an earlier merge whose worktree removal failed).
func (e *Engine) alreadyMerged(ctx context.Context, out *ReleaseOutcome) bool {
	return out.StartBranch != "" && git.CurrentBranch(ctx, e.workspaceRoot) == out.StartBranch &&
		git.IsAncestor(ctx, e.workspaceRoot, out.Branch, "HEAD")
}

// parkedTasks lists the codes of tasks that did not finish: not done and not
// cancelled. Slice S3 refines this with the parked-task state; until then an
// unfinished task is the only way a complete initiative can have one.
func (e *Engine) parkedTasks(ctx context.Context, initiativeID string) ([]string, error) {
	tasks, err := e.db.ListTasks(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	var parked []string
	for _, t := range tasks {
		if t.Status != domain.TaskDone && t.Status != domain.TaskCancelled && t.SupersededBy == "" {
			parked = append(parked, t.Code)
		}
	}
	return parked, nil
}
