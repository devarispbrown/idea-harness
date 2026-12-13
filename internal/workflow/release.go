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
	"github.com/devarispbrown/idea-harness/internal/fsdiff"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// autopilotEvent is the journal event type for release-worktree steps.
const autopilotEvent = "initiative.autopilot"

// releaseState serializes the creation of release worktrees, so two tasks of
// one wave cannot each create one. Nothing is cached: an initiative's
// worktree is found from its recorded branch on every call, so a worktree
// removed behind the harness's back is noticed at once.
type releaseState struct {
	mu sync.Mutex
}

// ErrReleaseWorktreeMissing is returned, wrapped, when an autopilot
// initiative's release worktree is gone. Apply, revert and restore refuse
// rather than fall back to the user's own checkout.
var ErrReleaseWorktreeMissing = errors.New("release worktree missing")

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
//
// rootFor is for reads that can safely look at the project root when the
// worktree is missing (project scale, conventions, toolchain detection). An
// operation that writes must use releaseRoot, which refuses instead.
func (e *Engine) rootFor(initiativeID string) string {
	if root, err := e.releaseRoot(initiativeID); err == nil {
		return root
	}
	return e.workspaceRoot
}

// releaseRoot is rootFor for operations that write. It returns the release
// worktree, the project root for an initiative that never used autopilot (or
// whose release was merged and its worktree removed on purpose), and
// ErrReleaseWorktreeMissing when the initiative belongs in a worktree that is
// not there: its branch is an autopilot release branch, or autopilot is on and
// it has none.
func (e *Engine) releaseRoot(initiativeID string) (string, error) {
	if e.workspaceRoot == "" || initiativeID == "" {
		return e.workspaceRoot, nil
	}
	ctx := context.Background()
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return "", err
	}
	if dir := e.releaseDirFor(ini.GitBranch); dir != "" {
		return dir, nil
	}
	release, merged := false, false
	if strings.HasPrefix(ini.GitBranch, "idea/") {
		release, merged = git.ReleaseBranchStatus(ctx, e.workspaceRoot, ini.GitBranch)
	}
	if release {
		if merged {
			return e.workspaceRoot, nil
		}
		return "", fmt.Errorf("%w: %s for %s is gone; `idea release approve` re-adds it from the branch and merges a finished release, and `idea run` recreates it for one still being built", ErrReleaseWorktreeMissing, git.ReleaseWorktreeDir+"/"+strings.TrimPrefix(ini.GitBranch, "idea/"), ini.GitBranch)
	}
	if e.cfg.Autopilot.Enabled {
		return "", fmt.Errorf("%w: autopilot is on and this initiative has none, so nothing is written into your checkout; set autopilot.enabled to false in harness.yaml to finish it there", ErrReleaseWorktreeMissing)
	}
	return e.workspaceRoot, nil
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
	root, err := e.releaseRoot(initiativeID)
	return err == nil && e.workspaceRoot != "" && root != e.workspaceRoot
}

// commitRoot is where an applied change set is committed. A missing worktree
// is an error here, never a fallback to the user's checkout.
func (e *Engine) commitRoot(initiativeID string) (root string, inRelease bool, err error) {
	root, err = e.releaseRoot(initiativeID)
	if err != nil {
		return "", false, err
	}
	return root, e.workspaceRoot != "" && root != e.workspaceRoot, nil
}

// EnsureAutopilotWorkspace gives an autopilot initiative its release
// worktree, creating it on first use: <root>/.idea/worktrees/<slug> on branch
// idea/<slug>, started from HEAD. It is called where execution of an
// initiative first starts, is safe to call again (and concurrently), and
// returns the existing worktree on later calls.
//
//   - An initiative that already has an idea/<slug> branch (autopilot enabled
//     mid-initiative after git.branch_per_initiative, or a release whose
//     worktree was removed) continues from that branch rather than orphaning
//     it with a -2 branch from HEAD.
//   - A worktree left on an idea/<slug> branch no initiative claims (a crash
//     between creating it and recording it) is adopted.
//
// It returns (nil, nil) when autopilot is off and the initiative has no
// worktree.
//
// Refused with an error: a project that is not a git repository (or has no
// commit yet), and an initiative that already applied change sets into the
// user's checkout without committing them, which autopilot will not move.
// A dirty checkout is not refused: the warning lists the paths and says they
// are not in the branch.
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

	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if dir := e.releaseDirFor(ini.GitBranch); dir != "" {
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
	if uncommitted, err := e.hasUncommittedApplied(ctx, initiativeID); err != nil {
		return nil, err
	} else if uncommitted {
		return nil, fmt.Errorf("workflow: this initiative already applied change sets into your checkout without committing them, and autopilot will not move or commit them; set autopilot.enabled to false in harness.yaml to finish it there")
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
	opts := git.WorktreeOptions{Claimed: func(branch string) bool { return e.branchClaimed(ctx, branch) }}
	if strings.HasPrefix(ini.GitBranch, "idea/") && git.BranchExists(ctx, e.workspaceRoot, ini.GitBranch) {
		opts.FromBranch = ini.GitBranch
	}
	wt, err := git.AddReleaseWorktree(ctx, e.workspaceRoot, seed, opts)
	if err != nil {
		return nil, fmt.Errorf("workflow: create the release worktree: %w", err)
	}
	if wt.Branch != ini.GitBranch {
		if err := e.db.SetInitiativeGitBranch(ctx, initiativeID, wt.Branch, store.ActorOrchestrator); err != nil {
			return nil, fmt.Errorf("workflow: record the release branch (the worktree %s is kept and adopted on the next run): %w", wt.Dir, err)
		}
	}

	op := fmt.Sprintf("release worktree ready: %s on %s, from %s; harness commits are unsigned", relTo(e.workspaceRoot, wt.Dir), wt.Branch, orDetached(wt.StartBranch))
	for _, w := range warnings {
		op += "; warning: " + w
		if e.log != nil {
			e.log.Warn("autopilot: "+w, "initiative", initiativeID)
		}
	}
	e.recordAutopilot(ctx, initiativeID, op)
	return &ReleaseWorkspace{Path: wt.Dir, Branch: wt.Branch, StartBranch: wt.StartBranch, Created: true, Warnings: warnings}, nil
}

// commitRevert commits a revert made inside a release worktree, with the
// change set's own subject prefixed "Revert ", so the branch that is merged
// matches the workspace. Outside a release worktree it does nothing. A failed
// commit is journaled and logged rather than failing the revert, which has
// already happened: finishRelease refuses to merge a worktree whose revert is
// uncommitted.
func (e *Engine) commitRevert(ctx context.Context, cs *domain.ChangeSet, patch *fsdiff.Patch, root string) {
	if root == "" || root == e.workspaceRoot {
		return
	}
	paths := make([]string, 0, len(patch.Files))
	for _, f := range patch.Files {
		paths = append(paths, f.Path)
	}
	if _, err := git.Commit(ctx, root, paths, "Revert "+e.commitMessage(ctx, cs)); err != nil {
		if e.log != nil {
			e.log.Warn("autopilot: could not commit a revert in the release worktree", "change_set", cs.HumanID, "err", err)
		}
		e.recordAutopilot(ctx, cs.InitiativeID, "revert of "+cs.HumanID+" is not committed: "+err.Error())
	}
}

// branchClaimed reports whether any initiative records branch as its own.
func (e *Engine) branchClaimed(ctx context.Context, branch string) bool {
	all, err := e.db.ListInitiatives(ctx)
	if err != nil {
		return true // cannot tell: do not adopt
	}
	for _, in := range all {
		if in.GitBranch == branch {
			return true
		}
	}
	return false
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

// releaseWarnings are the warnings EnsureAutopilotWorkspace recorded when it
// set the release worktree up (it appends them to the "release worktree ready"
// journal line as "; warning: ..."), oldest first, without repeats. They were
// only in the daemon log; the run report lists them. A read error is no
// warnings: the report must not fail over a note.
func (e *Engine) releaseWarnings(ctx context.Context, initiativeID string) []string {
	out := []string{}
	seen := map[string]bool{}
	since := int64(0)
	for {
		rows, err := e.db.ListEventsForInitiative(ctx, initiativeID, since, 500)
		if err != nil {
			return out
		}
		for _, r := range rows {
			since = r.Seq
			if r.EventType != autopilotEvent {
				continue
			}
			_, rest, ok := strings.Cut(r.Operation, "; warning: ")
			if !ok {
				continue
			}
			for _, w := range strings.Split(rest, "; warning: ") {
				if w = strings.TrimSpace(w); w != "" && !seen[w] {
					seen[w] = true
					out = append(out, w)
				}
			}
		}
		if len(rows) < 500 {
			return out
		}
	}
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
// autopilot.auto_merge is on, release_gate is off, no task is parked, the
// worktree has no uncommitted tracked change and every applied change set has
// a commit. In every other case it records why and leaves the branch for
// RetryAutopilotMerge. It returns (nil, nil) for an initiative with no release
// worktree or one that is not complete.
//
// It never forces, stashes or resets anything in the user's checkout.
func (e *Engine) FinishAutopilot(ctx context.Context, initiativeID string) (*ReleaseOutcome, error) {
	return e.finishRelease(ctx, initiativeID, false)
}

// RetryAutopilotMerge merges a release whose automatic merge was skipped, or
// finishes removing the worktree of one that merged. It is what an explicit
// release approval calls, so it ignores auto_merge, release_gate and parked
// tasks; it still refuses a worktree with uncommitted tracked changes or an
// applied change set with no commit, and the merge itself refuses, as ever, on
// a conflict or on uncommitted changes that git will not merge over.
func (e *Engine) RetryAutopilotMerge(ctx context.Context, initiativeID string) (*ReleaseOutcome, error) {
	if err := e.restoreReleaseWorktree(ctx, initiativeID); err != nil {
		return nil, err
	}
	out, err := e.finishRelease(ctx, initiativeID, true)
	if err == nil && out == nil {
		return nil, fmt.Errorf("workflow: initiative %s has no release worktree to merge (already merged, or autopilot never ran on it)", initiativeID)
	}
	return out, err
}

// restoreReleaseWorktree re-adds the release worktree of an initiative whose
// idea/<slug> branch exists, is not merged and has lost its worktree (removed
// by hand, or by a crash), so an explicit merge can go on. The worktree is
// made from that branch, never from HEAD, so no commit is lost or duplicated.
// It does nothing when the worktree is there, the branch is merged or gone, or
// the initiative has no release branch.
func (e *Engine) restoreReleaseWorktree(ctx context.Context, initiativeID string) error {
	if e.workspaceRoot == "" {
		return nil
	}
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(ini.GitBranch, "idea/") {
		return nil
	}
	e.release.mu.Lock()
	defer e.release.mu.Unlock()
	if e.releaseDirFor(ini.GitBranch) != "" {
		return nil
	}
	if release, merged := git.ReleaseBranchStatus(ctx, e.workspaceRoot, ini.GitBranch); !release || merged {
		return nil
	}
	wt, err := git.AddReleaseWorktree(ctx, e.workspaceRoot, ini.GitBranch, git.WorktreeOptions{FromBranch: ini.GitBranch})
	if err != nil {
		return fmt.Errorf("workflow: re-add the release worktree for %s: %w", ini.GitBranch, err)
	}
	if wt.Branch != ini.GitBranch {
		// The branch is checked out elsewhere, so git made a sibling branch;
		// merging that would not be the release the initiative records.
		return fmt.Errorf("workflow: %s is checked out somewhere else, so its worktree cannot be re-added; check out another branch there and run `idea release approve` again", ini.GitBranch)
	}
	e.recordAutopilot(ctx, initiativeID, fmt.Sprintf("release worktree re-added: %s on %s, from the branch", relTo(e.workspaceRoot, wt.Dir), wt.Branch))
	return nil
}

// finishRelease runs finishReleaseInner and journals how the branch ended
// (autopilot.merged, or autopilot.merge_skipped with the reason), which is
// what the status read, the run report and the inbox's release item are built
// from.
func (e *Engine) finishRelease(ctx context.Context, initiativeID string, explicit bool) (*ReleaseOutcome, error) {
	out, err := e.finishReleaseInner(ctx, initiativeID, explicit)
	switch {
	case err != nil:
		e.apAppend(ctx, initiativeID, apEvMergeSkip, apRecord{Why: "the merge failed: " + err.Error()})
	case out != nil && out.Merged:
		e.apAppend(ctx, initiativeID, apEvMerged, apRecord{MergeSHA: out.MergeSHA,
			Why: fmt.Sprintf("merged %s into %s", out.Branch, out.StartBranch)})
	case out != nil && out.Skipped != "":
		e.apAppend(ctx, initiativeID, apEvMergeSkip, apRecord{Why: out.Skipped})
	}
	return out, err
}

func (e *Engine) finishReleaseInner(ctx context.Context, initiativeID string, explicit bool) (*ReleaseOutcome, error) {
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
	// Checked again under the lock: a discard or another merge may have removed
	// the worktree while this call waited for it.
	if !e.hasReleaseWorktree(initiativeID) {
		return nil, nil
	}

	dir := e.rootFor(initiativeID)
	out := &ReleaseOutcome{Branch: ini.GitBranch, StartBranch: git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch)}
	// Whatever is merged must be exactly what was committed: an uncommitted
	// tracked change in the worktree (a revert nobody committed, an apply
	// whose commit failed) or an applied change set with no commit would be
	// left out of, or worse, put back into, the branch that lands.
	if skip, err := e.releaseNotCommitted(ctx, initiativeID, dir); err != nil {
		return nil, err
	} else if skip != "" {
		out.Skipped = skip
		e.recordAutopilot(ctx, initiativeID, "merge skipped: "+skip+"; the commits stay on "+out.Branch)
		return out, nil
	}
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
		// A git subject keeps the idea's leading verb ("Add ..."); ShortTitle
		// drops it because it is a UI label.
		title := domain.CommitSubject(ini.Description)
		if title == "" {
			title = domain.CommitSubject(ini.Title)
		}
		if title == "" {
			title = ini.ShortTitle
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
		if err := git.MarkReleaseMerged(ctx, e.workspaceRoot, out.Branch); err != nil {
			out.Warning = err.Error()
		}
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

// releaseNotCommitted returns why the release cannot be merged yet because
// its worktree and its commits disagree, or "".
func (e *Engine) releaseNotCommitted(ctx context.Context, initiativeID, dir string) (string, error) {
	if changed, err := git.TrackedChanges(ctx, dir); err != nil {
		return "", err
	} else if len(changed) > 0 {
		return "the release worktree has uncommitted tracked changes (" + strings.Join(changed, ", ") + ")", nil
	}
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return "", err
	}
	var missing []string
	for _, cs := range sets {
		if cs.Status == domain.ChangeSetApplied && cs.GitCommitSHA == "" {
			missing = append(missing, cs.HumanID)
		}
	}
	if len(missing) > 0 {
		return "applied change set(s) with no commit: " + strings.Join(missing, ", "), nil
	}
	return "", nil
}

// alreadyMerged reports whether the release branch is already part of the
// user's checkout (an earlier merge whose worktree removal failed).
func (e *Engine) alreadyMerged(ctx context.Context, out *ReleaseOutcome) bool {
	return out.StartBranch != "" && git.CurrentBranch(ctx, e.workspaceRoot) == out.StartBranch &&
		git.IsAncestor(ctx, e.workspaceRoot, out.Branch, "HEAD")
}

// parkedTasks lists the codes of tasks that did not finish: neither done,
// cancelled nor superseded. A parked-task state of its own comes with the
// fix loop (slice S3); until then an unfinished task is the only way a
// complete initiative can have one.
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
