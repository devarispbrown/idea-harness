package workflow

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// The status read behind `idea watch` and the web UI's progress views, the
// inbox, and the release commands `idea release approve|discard` (milestone 10,
// S4).

// Errors the daemon maps to 409.
var (
	// ErrAutopilotOff: the project has autopilot switched off.
	ErrAutopilotOff = errors.New("workflow: autopilot is not enabled for this project (set autopilot.enabled)")
	// ErrNoRelease: the initiative has no release branch or worktree to act on.
	ErrNoRelease = errors.New("workflow: this initiative has no release branch to act on (it never ran under autopilot, or its release was already merged and discarded)")
	// ErrNotResumable: the run is parked on something resuming cannot clear.
	ErrNotResumable = errors.New("workflow: this run is not parked on something resuming can clear")
	// ErrInitiativeBusy: an operation holds the initiative.
	ErrInitiativeBusy = errors.New("workflow: an operation is running on this initiative; try again when it ends")
	// ErrAlreadyMerged: a pull request for a branch that is already in the start branch.
	ErrAlreadyMerged = errors.New("workflow: the release is already merged into the branch it started from, so there is nothing to open a pull request for")
	// ErrNothingToReview: the branch has no commits the start branch lacks.
	ErrNothingToReview = errors.New("workflow: the release branch has no commits that the branch it started from lacks, so there is nothing to open a pull request for")
	// ErrNothingToMerge: nothing was built on the release branch (no change
	// set applied, no task done), so a branch with no commits of its own is
	// not "already merged" -- there was never anything to merge.
	ErrNothingToMerge = errors.New("workflow: nothing was built on the release branch, so there is nothing to merge (`idea status` says why: a failed run retries with `idea run --retry`, a parked task with `idea resolve`)")
	// ErrRunNotFinished: discarding a release whose run has not ended.
	ErrRunNotFinished = errors.New("workflow: the run has not finished; a release can be discarded once it is complete or failed")
)

// AutopilotTaskView is one task of the plan as `idea watch` shows it.
type AutopilotTaskView struct {
	Code        string `json:"code"`
	Title       string `json:"title"`
	Wave        int    `json:"wave"`
	Status      string `json:"status"` // waiting | running | applied | parked | cancelled
	Round       int    `json:"round"`
	MaxRounds   int    `json:"max_rounds"`
	LastFailure string `json:"last_failure"`
	ChangeSet   string `json:"change_set"`
	ParkReason  string `json:"park_reason"`
}

// AutopilotStatus is what an autopilot run is doing right now.
type AutopilotStatus struct {
	Enabled bool `json:"enabled"`
	// Driven is true when autopilot runs this initiative: it has a release
	// branch (idea/*) or any autopilot journal event. It differs from Enabled,
	// which is the project's switch: an initiative built by hand before
	// autopilot was turned on is not driven, and keeps its manual controls.
	Driven        bool                `json:"driven"`
	State         string              `json:"state"`
	Why           string              `json:"why"`
	DriverRunning bool                `json:"driver_running"`
	Branch        string              `json:"branch"`
	StartBranch   string              `json:"start_branch"`
	Merge         *ReleaseMerge       `json:"merge"`
	Tasks         []AutopilotTaskView `json:"tasks"`
	Report        *AutopilotReport    `json:"report"`
}

// AutopilotStatus builds the status from the journal, the tasks and the
// report. driverRunning is the daemon's knowledge (a driver goroutine is
// alive), which the engine cannot see.
func (e *Engine) AutopilotStatus(ctx context.Context, initiativeID string, driverRunning bool) (*AutopilotStatus, error) {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	// The event log is read once for the whole request.
	entries, err := e.apJournal(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	rep, err := e.reportFrom(ctx, initiativeID, entries)
	if err != nil {
		return nil, err
	}
	st := apFold(entries)
	enabled := e.AutopilotEnabled()
	out := &AutopilotStatus{
		Enabled: enabled, DriverRunning: driverRunning,
		Driven: strings.HasPrefix(ini.GitBranch, "idea/") || len(entries) > 0,
		Branch: rep.Branch, StartBranch: rep.StartBranch, Merge: rep.Merge, Report: rep,
		Tasks: []AutopilotTaskView{},
	}

	tasks, err := e.db.ListTasks(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	newest := map[string]domain.ChangeSet{}
	for _, cs := range sets {
		if cur, ok := newest[cs.TaskID]; !ok || domain.NewerChangeSetInScanOrder(cs, cur) {
			newest[cs.TaskID] = cs
		}
	}
	running := apRunningTasks(entries)
	waves, err := e.taskWaves(ctx, initiativeID, tasks)
	if err != nil {
		return nil, err
	}
	ap := e.snapshotConfig().cfg.Autopilot
	current := ""
	for _, t := range tasks {
		if t.SupersededBy != "" {
			continue
		}
		ts := st.Tasks[t.ID]
		v := AutopilotTaskView{Code: t.Code, Title: t.Title, Wave: waves[t.ID], MaxRounds: ts.roundLimit(ap.RoundsPerTask())}
		if ts != nil {
			v.Round = ts.Rounds
			v.LastFailure = humanizeSignals(ts.Last)
		}
		if cs, ok := newest[t.ID]; ok {
			v.ChangeSet = cs.HumanID
		}
		applied := false
		if t.Status == domain.TaskDone {
			applied = true
		} else if ok, err := e.taskHasAppliedChangeSet(ctx, t.ID); err == nil {
			applied = ok
		}
		switch {
		case t.Status == domain.TaskCancelled:
			v.Status = "cancelled"
		case ts != nil && ts.Parked:
			v.Status, v.ParkReason = "parked", string(ts.ParkReason)
			if v.LastFailure == "" {
				v.LastFailure = oneLine(ts.ParkWhy, 160)
			}
		case applied:
			v.Status = "applied"
		case running[t.ID]:
			v.Status = "running"
			current = fmt.Sprintf("%s (round %d of %d)", t.Code, v.Round, v.MaxRounds)
		default:
			v.Status = "waiting"
		}
		out.Tasks = append(out.Tasks, v)
	}
	sort.SliceStable(out.Tasks, func(i, j int) bool {
		if out.Tasks[i].Wave != out.Tasks[j].Wave {
			return out.Tasks[i].Wave < out.Tasks[j].Wave
		}
		return out.Tasks[i].Code < out.Tasks[j].Code
	})

	out.State, out.Why = apStateOf(ini, st, rep, enabled, driverRunning, current, len(entries) > 0)
	return out, nil
}

// apStateOf names the run's state in one word and one sentence.
func apStateOf(ini domain.Initiative, st apState, rep *AutopilotReport, enabled, driver bool, current string, hasJournal bool) (string, string) {
	switch {
	case !enabled && !hasJournal:
		return "off", "autopilot is off for this project"
	case ini.Status == domain.InitiativeFailed:
		why := ini.FailureReason
		if why == "" {
			why = "the initiative failed; `idea run --retry` runs it again"
		}
		return "failed", oneLine(why, 200)
	case ini.Status == domain.InitiativeComplete:
		switch {
		case rep.Merge != nil && rep.Merge.Merged:
			return "merged", "merged " + rep.Branch + orEmpty(" into ", rep.StartBranch)
		case rep.Merge != nil && rep.Merge.SkippedReason != "":
			return "complete", "complete; not merged: " + rep.Merge.SkippedReason + " (`idea release approve` merges it)"
		case rep.Branch != "":
			return "complete", "complete; `idea release approve` merges " + rep.Branch
		}
		return "complete", "complete"
	case ini.Status == domain.InitiativeNeedsHumanJudgment:
		reason, why := apFirstPark(st)
		if reason == "" {
			reason = ini.JudgmentReason
		}
		if g := apGateWhy(reason); why == "" && g != "" {
			// A gate stop is not a park on something that went wrong: say what
			// it waits for, not "parked on plan_gate: see `idea inbox`".
			return "parked", g
		}
		if why == "" {
			why = "see `idea inbox`"
		}
		return "parked", fmt.Sprintf("parked on %s: %s", reason, oneLine(why, 200))
	case !enabled && !driver:
		// Autopilot was turned off after it started this initiative (the
		// advice a failed start gives). It is not waiting or paused: nothing
		// will drive it, and calling it so made `idea run` follow a driver
		// that never came (UX pass 2026-12). `off` hands it to the manual
		// loop.
		return "off", "autopilot is off for this project now; `idea run` takes the work on by hand"
	case st.Paused && !driver:
		return "paused", "the daemon restarted; the run picks up where it stopped"
	case driver && current != "":
		return "running", "working on " + current
	case driver:
		return "running", "autopilot is driving the release"
	case ini.Status == domain.InitiativeRunning:
		return "waiting", "an operation is running on the initiative"
	}
	return "waiting", "waiting for the next step (" + string(ini.Status) + ")"
}

// apRunningTasks is the set of tasks whose newest round has no result yet.
func apRunningTasks(entries []apEntry) map[string]bool {
	out := map[string]bool{}
	for _, en := range entries {
		switch en.Type {
		case apEvRound:
			out[en.Rec.TaskID] = true
		case apEvResult, apEvPark:
			delete(out, en.Rec.TaskID)
		}
	}
	return out
}

// taskWaves numbers the tasks by dependency depth: a task with no dependency is
// wave 0, any other is one more than the deepest task it waits on.
func (e *Engine) taskWaves(ctx context.Context, initiativeID string, tasks []domain.Task) (map[string]int, error) {
	edges, err := e.db.ListGraphEdges(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	deps := map[string][]string{}
	for _, ed := range edges {
		if ed.EdgeType == domain.EdgeDependsOn && ed.FromType == "task" && ed.ToType == "task" {
			deps[ed.FromID] = append(deps[ed.FromID], ed.ToID)
		}
	}
	live := map[string]bool{}
	for _, t := range tasks {
		live[t.ID] = true
	}
	memo := map[string]int{}
	var depth func(id string, seen map[string]bool) int
	depth = func(id string, seen map[string]bool) int {
		if w, ok := memo[id]; ok {
			return w
		}
		if seen[id] {
			return 0 // a cycle is a plan defect the plan check reports; do not loop
		}
		seen[id] = true
		w := 0
		for _, d := range deps[id] {
			if live[d] {
				if dw := depth(d, seen) + 1; dw > w {
					w = dw
				}
			}
		}
		delete(seen, id)
		memo[id] = w
		return w
	}
	out := map[string]int{}
	for _, t := range tasks {
		out[t.ID] = depth(t.ID, map[string]bool{})
	}
	return out, nil
}

// humanizeSignals turns the journal's signal names into one line.
func humanizeSignals(signals []string) string {
	var out []string
	for _, s := range signals {
		kind, name, _ := strings.Cut(s, ":")
		switch kind {
		case "check":
			name, _, _ = strings.Cut(name, "#")
			out = append(out, name+" failed")
		case "criterion":
			out = append(out, criterionLabel(name)+" failed")
		default:
			name, _, _ = strings.Cut(name, "#")
			name, path, ok := strings.Cut(name, "@")
			if ok && path != "" {
				name += " in " + path
			}
			out = append(out, "finding: "+name)
		}
	}
	return strings.Join(out, "; ")
}

// Resume ------------------------------------------------------------------------

// ResumeAutopilot unparks the run's parked tasks (task, when given, names the
// one) with one more round each, and puts a run that parked itself on them back
// to work. The caller starts the driver. A run parked on something else (the
// PRD or plan review, a spending budget) is refused with ErrNotResumable and
// the way out.
func (e *Engine) ResumeAutopilot(ctx context.Context, initiativeID, task string) error {
	if !e.AutopilotEnabled() {
		return ErrAutopilotOff
	}
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return err
	}
	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return err
	}
	parked := e.apParkedList(st)
	if task != "" {
		found := false
		for _, p := range parked {
			found = found || strings.EqualFold(p.Task, task)
		}
		if !found {
			return fmt.Errorf("%w: %s is not parked", ErrNotResumable, task)
		}
	}
	if ini.Status == domain.InitiativeRunning {
		return ErrInitiativeBusy
	}
	if ini.Status == domain.InitiativeNeedsHumanJudgment {
		switch ini.JudgmentReason {
		case domain.JudgmentFixRoundsExhausted, domain.JudgmentHardStop, domain.JudgmentCapHit:
		case domain.JudgmentBudget:
			return fmt.Errorf("%w: the measured-dollar budget is spent; raise it with `idea budget --set <usd>` and the run resumes by itself", ErrNotResumable)
		default:
			return fmt.Errorf("%w: it is waiting on %s; `idea inbox` says what to decide", ErrNotResumable, ini.JudgmentReason)
		}
	}
	for _, p := range parked {
		if task == "" || strings.EqualFold(p.Task, task) {
			if err := e.UnparkAutopilotTaskRounds(ctx, initiativeID, p.Task, 1); err != nil {
				return err
			}
		}
	}
	if ini.Status == domain.InitiativeNeedsHumanJudgment {
		if err := e.db.TransitionInitiative(ctx, initiativeID, domain.InitiativePlanApproved, store.HumanActor,
			domain.InitiativeNeedsHumanJudgment); err != nil {
			return err
		}
		e.apAppendAs(ctx, initiativeID, apEvUnpark, apRecord{Why: "resumed by a person"}, store.HumanActor)
	}
	return nil
}

// Release -----------------------------------------------------------------------

// ReleaseApproval is what approving a release did.
type ReleaseApproval struct {
	ReleaseMerge
	PRURL string `json:"pr_url"`
}

// ApproveRelease is `idea release approve`. Without pr it retries the merge
// (RetryAutopilotMerge: it ignores auto_merge, release_gate and parked tasks,
// and never forces, stashes or resets anything). With pr it opens a pull
// request for the branch against the branch it started from, and leaves the
// branch unmerged. A branch that is already merged answers as merged.
func (e *Engine) ApproveRelease(ctx context.Context, initiativeID string, pr bool) (*ReleaseApproval, error) {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if ini.Status == domain.InitiativeRunning {
		return nil, ErrInitiativeBusy
	}
	if !strings.HasPrefix(ini.GitBranch, "idea/") || e.workspaceRoot == "" {
		return nil, ErrNoRelease
	}
	release, merged := git.ReleaseBranchStatus(ctx, e.workspaceRoot, ini.GitBranch)
	if !release && !e.hasReleaseWorktree(initiativeID) {
		return nil, ErrNoRelease
	}
	if pr {
		start := git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch)
		switch {
		case merged:
			return nil, ErrAlreadyMerged
		case start != "" && git.IsAncestor(ctx, e.workspaceRoot, ini.GitBranch, start):
			return nil, ErrNothingToReview
		}
		url, err := e.createPR(ctx, initiativeID, git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch))
		if err != nil {
			return nil, err
		}
		return &ReleaseApproval{PRURL: url}, nil
	}
	if built, err := e.anythingBuilt(ctx, initiativeID); err != nil {
		return nil, err
	} else if !built {
		return nil, ErrNothingToMerge
	}
	if merged && !e.hasReleaseWorktree(initiativeID) {
		// Already merged: answer with the commit the merge recorded, so a
		// second approval does not look like a merge with no commit.
		sha := ""
		if entries, err := e.apJournal(ctx, initiativeID); err == nil {
			for _, en := range entries {
				if en.Type == apEvMerged && en.Rec.MergeSHA != "" {
					sha = en.Rec.MergeSHA
				}
			}
		}
		return &ReleaseApproval{ReleaseMerge: ReleaseMerge{Merged: true, MergeSHA: sha}}, nil
	}
	out, err := e.RetryAutopilotMerge(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	return &ReleaseApproval{ReleaseMerge: ReleaseMerge{Merged: out.Merged, SkippedReason: out.Skipped, MergeSHA: out.MergeSHA}}, nil
}

// DiscardRelease is `idea release discard`: it removes the release worktree and
// deletes idea/<slug>, without force. It refuses (git.ErrReleaseNotMerged) a
// branch that is not merged into the branch it started from.
func (e *Engine) DiscardRelease(ctx context.Context, initiativeID string) error {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return err
	}
	if ini.Status != domain.InitiativeComplete && ini.Status != domain.InitiativeFailed {
		return ErrRunNotFinished
	}
	if !strings.HasPrefix(ini.GitBranch, "idea/") || e.workspaceRoot == "" {
		return ErrNoRelease
	}
	if release, _ := git.ReleaseBranchStatus(ctx, e.workspaceRoot, ini.GitBranch); !release && !git.BranchExists(ctx, e.workspaceRoot, ini.GitBranch) {
		return ErrNoRelease
	}
	e.mu.Lock() // no apply may write while the worktree is removed
	defer e.mu.Unlock()
	dir := e.releaseDirFor(ini.GitBranch)
	if err := git.DiscardRelease(ctx, e.workspaceRoot, dir, ini.GitBranch, git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch)); err != nil {
		return err
	}
	e.recordAutopilot(ctx, initiativeID, "release discarded: "+ini.GitBranch+" and its worktree were removed")
	return nil
}
