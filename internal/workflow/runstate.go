package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/executor"
	"github.com/devarispbrown/idea-harness/internal/fsdiff"
	"github.com/devarispbrown/idea-harness/internal/risk"
	"github.com/devarispbrown/idea-harness/internal/security"
)

// ---------- live agent output ----------

// liveOutputLines is how much of a running agent's output the live view shows.
const liveOutputLines = 100

// liveOutputTTL bounds how often a viewer's poll reaches `docker logs`: every
// open tab polls, and each read is a process spawn.
const liveOutputTTL = 1500 * time.Millisecond

// liveAttempt is a running agent the UI can watch. It is registered under its
// own lock, never e.mu: Execute holds e.mu for the whole run, and a viewer
// asking for output must not wait for the run to finish.
type liveAttempt struct {
	tailer    executor.OutputTailer
	attemptID string
	redactor  *security.Redactor

	mu       sync.Mutex // serialises refreshes and the state flags
	started  bool       // the agent's container is running
	done     bool       // the agent has finished; the run is in its checks
	cachedAt time.Time

	// cacheMu guards cached alone, so a reader can take the last output
	// while another reader's refresh is waiting on docker.
	cacheMu sync.Mutex
	cached  string

	// run is the agent run's identity, recorder and steering notes, set once
	// the run exists (runevents.go). Guarded by the engine's liveMu.
	run *liveRun
}

func (a *liveAttempt) getCached() string {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	return a.cached
}

func (a *liveAttempt) setCached(s string) {
	a.cacheMu.Lock()
	a.cached = s
	a.cacheMu.Unlock()
}

// Live output states, as reported to clients.
const (
	LiveIdle     = "idle"     // no run in progress
	LiveStarting = "starting" // a run is preparing: planning, copying the workspace
	LiveRunning  = "running"  // the agent is running
	LiveFinished = "finished" // the agent is done; the run is in its checks
)

// liveKey keys the live map per (initiative, task), so a parallel wave's tasks
// each register their own running agent without clobbering one another.
func liveKey(initiativeID, taskID string) string {
	return initiativeID + "\x00" + taskID
}

// firstLiveFor returns the first running entry for an initiative (deterministic
// by sorted key), for the initiative-level read surfaces (output, run view,
// steering) that predate per-task liveness.
func (e *Engine) firstLiveFor(initiativeID string) *liveAttempt {
	prefix := initiativeID + "\x00"
	best := ""
	for k := range e.live {
		if strings.HasPrefix(k, prefix) && (best == "" || k < best) {
			best = k
		}
	}
	if best == "" {
		return nil
	}
	return e.live[best]
}

// setLiveStarting registers a run that has not started its agent yet, so the
// UI does not read "nothing registered" as "the agent finished" through the
// planner call and the workspace copy.
func (e *Engine) setLiveStarting(initiativeID, taskID string) {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if e.live == nil {
		e.live = map[string]*liveAttempt{}
	}
	e.live[liveKey(initiativeID, taskID)] = &liveAttempt{redactor: e.redactor}
}

func (e *Engine) setLive(initiativeID, taskID string, t executor.OutputTailer, attemptID string) {
	key := liveKey(initiativeID, taskID)
	e.liveMu.Lock()
	a := e.live[key]
	if a == nil {
		if e.live == nil {
			e.live = map[string]*liveAttempt{}
		}
		a = &liveAttempt{redactor: e.redactor}
		e.live[key] = a
	}
	e.liveMu.Unlock()
	a.mu.Lock()
	a.tailer, a.attemptID, a.started = t, attemptID, true
	a.mu.Unlock()
}

// markLiveDone records that the agent has finished. Collect has removed its
// container, so there is no more output; saying "running" with an empty log
// for the length of the build and test checks read as a hang.
//
// final is the agent's last output, read before Collect removed it, so the
// view keeps the end of the log rather than a cache up to 1.5 s old.
func (e *Engine) markLiveDone(initiativeID, taskID, final string) {
	e.liveMu.Lock()
	a := e.live[liveKey(initiativeID, taskID)]
	e.liveMu.Unlock()
	if a != nil {
		a.mu.Lock()
		a.done = true
		if final != "" {
			a.setCached(final)
		}
		a.mu.Unlock()
	}
}

func (e *Engine) clearLive(initiativeID, taskID string) {
	e.liveMu.Lock()
	delete(e.live, liveKey(initiativeID, taskID))
	e.liveMu.Unlock()
}

// AgentOutput returns the end of a running agent's output for an initiative,
// redacted and sanitized, and whether the agent is still running. It never
// takes e.mu.
func (e *Engine) AgentOutput(ctx context.Context, initiativeID string) (state string, output string) {
	e.liveMu.Lock()
	a := e.firstLiveFor(initiativeID)
	e.liveMu.Unlock()
	if a == nil {
		return LiveIdle, ""
	}
	// One reader refreshes; anyone arriving meanwhile gets the cache rather
	// than queueing behind a slow `docker logs`. Queued readers tied up the
	// browser's connections to the daemon, Stop's included.
	if !a.mu.TryLock() {
		return LiveRunning, a.getCached()
	}
	defer a.mu.Unlock()
	switch {
	case a.done:
		return LiveFinished, a.getCached()
	case !a.started:
		return LiveStarting, ""
	case time.Since(a.cachedAt) < liveOutputTTL:
		return LiveRunning, a.getCached()
	}
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := a.tailer.OutputTail(tctx, a.attemptID, liveOutputLines)
	if a.redactor != nil {
		out = a.redactor.RedactString(out)
	} else {
		out = security.Redact(out)
	}
	a.setCached(out)
	a.cachedAt = time.Now()
	return LiveRunning, out
}

// ---------- resumable runs ----------

// partialWork is what a stopped run had written, kept so the next run of the
// same task continues from it rather than from nothing.
type partialWork struct {
	TaskID    string              `json:"task_id"`
	Files     []domain.FileChange `json:"files"`
	Dropped   string              `json:"dropped,omitempty"` // why nothing was kept
	CreatedAt time.Time           `json:"created_at"`
}

// PartialWorkInfo describes a kept partial for clients.
type PartialWorkInfo struct {
	TaskID string `json:"task_id"`
	Files  int    `json:"files"`
	// Note is set when the stopped run's files were not kept, and why.
	Note string `json:"note,omitempty"`
}

// partialPath is beside the task's work root, not inside it: seeding removes
// the work root before every run. Per-task so concurrent tasks keep their own
// stopped-run files.
func (e *Engine) partialPath(initiativeID, taskID string) string {
	root := e.workRoot
	if root == "" {
		root = os.TempDir()
	}
	return filepath.Join(root, "work", ".partial-"+initiativeID+"-"+taskID+".json")
}

// capturePartial keeps what a run that ended without a change set had
// written. Called only after the agent's container is confirmed gone, so
// nothing is still writing. Best effort: it logs and returns on any failure,
// and never replaces the run's own error. ctx may be cancelled -- a Stop and
// a daemon shutdown are the reasons it runs -- so it works on a detached one.
//
// It always logs its own outcome, including "nothing to keep" (review defect
// F: "Stop is unverifiable" -- a real run's daemon.log had no line at all
// after a Stop, on either the success or the early-return path, so there was
// no way to tell "capturePartial ran and the agent genuinely had not written
// anything yet" apart from "capturePartial never ran" or "it silently
// swallowed an error somewhere else"). Every path below now says which one
// happened.
func (e *Engine) capturePartial(ctx context.Context, initiativeID, taskID, workRoot string, before fsdiff.Manifest) {
	ctx = context.WithoutCancel(ctx)
	e.log.Info("stopped run: checking for files to keep", "initiative", initiativeID, "task", taskID)
	// Same untrusted-content treatment as the normal after-snapshot (review
	// defect #2): a stopped run's work root can carry the same downloaded
	// toolchain a completed one can.
	after, err := fsdiff.Snapshot(workRoot, e.afterRunSnapshotOptions(e.rootFor(initiativeID))...)
	if err != nil {
		e.log.Warn("could not keep the stopped run's files", "initiative", initiativeID, "err", err)
		return
	}
	files := fsdiff.Diff(before, after)
	if len(files) == 0 {
		e.log.Info("stopped run: nothing to keep", "initiative", initiativeID, "task", taskID)
		return
	}
	pw := partialWork{TaskID: taskID, CreatedAt: time.Now()}
	// The same gate persistDiff has: content that trips it is never written to
	// the redaction-free store. Consistent with the execute-time sweep (review
	// D2/A1): only a real credential drops the kept files, not a vocabulary
	// marker, and an allowlisted fingerprint is ignored here too.
	allowlist, allowlistErr := e.secretAllowlist(ctx)
	if allowlistErr != nil {
		e.log.Warn("could not load the secret allowlist; keeping the stopped run's files unswept against it", "initiative", initiativeID, "err", allowlistErr)
	}
	credMatches := filterAllowlisted(e.scanWorkRootForCredentials(workRoot, files), allowlist)
	diffText := e.renderDiffTextFromWorkRoot(workRoot, files)
	if len(credMatches) > 0 || hasBlockingRiskSignal(risk.RiskSignals(ctx, "", diffText)) {
		pw.Dropped = "the files it wrote looked like they contained a secret, so they were not kept"
	} else if err := e.persistDiff(workRoot, files); err != nil {
		e.log.Warn("could not keep the stopped run's files", "initiative", initiativeID, "err", err)
		return
	} else {
		pw.Files = files
	}
	if err := writeJSONAtomic(e.partialPath(initiativeID, taskID), pw); err != nil {
		e.log.Warn("could not record the stopped run's files", "initiative", initiativeID, "err", err)
		return
	}
	e.log.Info("kept the stopped run's files", "initiative", initiativeID, "task", taskID, "files", len(pw.Files), "dropped", pw.Dropped)
}

// readPartial returns a task's kept partial, or nil. A corrupt or unreadable
// file is treated as absent: a torn write must not stop a run.
func (e *Engine) readPartial(initiativeID, taskID string) *partialWork {
	data, err := os.ReadFile(e.partialPath(initiativeID, taskID))
	if err != nil {
		return nil
	}
	var pw partialWork
	if err := json.Unmarshal(data, &pw); err != nil || pw.TaskID == "" {
		_ = os.Remove(e.partialPath(initiativeID, taskID))
		return nil
	}
	return &pw
}

// PartialWork describes the next ready task's kept partial, or nil — the one a
// re-run would carry, mirroring nextReadyTask.
func (e *Engine) PartialWork(initiativeID string) *PartialWorkInfo {
	task, err := e.nextReadyTask(context.Background(), initiativeID)
	if err != nil {
		return nil
	}
	pw := e.readPartial(initiativeID, task.ID)
	if pw == nil {
		return nil
	}
	return &PartialWorkInfo{TaskID: pw.TaskID, Files: len(pw.Files), Note: pw.Dropped}
}

// DiscardPartial throws the initiative's kept partials away — every task's, not
// one. It is called by "Start over", and by reopening a phase or revising the
// plan, which can change the task a partial belongs to.
func (e *Engine) DiscardPartial(initiativeID string) error {
	root := e.workRoot
	if root == "" {
		root = os.TempDir()
	}
	matches, err := filepath.Glob(filepath.Join(root, "work", ".partial-"+initiativeID+"-*.json"))
	if err != nil {
		return err
	}
	for _, m := range matches {
		if err := os.Remove(m); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if len(matches) > 0 {
		e.log.Info("discarded the stopped run's files", "initiative", initiativeID, "files", len(matches))
	}
	return nil
}

// carryResult is what resumePartial did, for the change set's finding.
type carryResult struct {
	// digests is each carried path's content digest ("" for a delete), so
	// Execute can tell what the agent itself changed from what it carried.
	digests map[string]string
	carried []string
	skipped []string // "path: reason"
	note    string
	// from is the change set a fix round continued from; "" for a stopped run.
	from string
}

// resumePartial writes a kept partial for taskID into a freshly seeded work
// root, after the before snapshot so the carried files are part of the diff.
// A file is carried only where the seed still matches what the stopped run
// started from -- fsdiff.StaleBase's rule, applied to the seed: an add only
// if the path is absent, an edit only if the file is unchanged. Anything else
// changed in the workspace since, and carrying it would overwrite that.
func (e *Engine) resumePartial(initiativeID, taskID, workRoot string) *carryResult {
	pw := e.readPartial(initiativeID, taskID)
	if pw == nil {
		return nil
	}
	// The record is NOT removed here. A run that fails before it produces a
	// change set -- Docker down, an image pull failing, Stop during start --
	// would otherwise lose the kept files for good. Execute removes it once
	// the change set that carries them exists.
	if pw.TaskID != taskID {
		_ = os.Remove(e.partialPath(initiativeID, taskID))
		e.log.Info("discarded a stopped run's files kept for a different task", "initiative", initiativeID, "task", pw.TaskID)
		return nil
	}
	res := &carryResult{note: pw.Dropped, digests: map[string]string{}}
	e.writeCarried(workRoot, pw.Files, res)
	e.log.Info("carried a stopped run's files into this run", "initiative", initiativeID, "task", taskID,
		"carried", len(res.carried), "skipped", len(res.skipped))
	return res
}

// agentChanged is files minus the carried ones the agent left exactly as
// carried: what the agent itself did in this run.
func (r *carryResult) agentChanged(files []domain.FileChange) []domain.FileChange {
	if r == nil || len(r.digests) == 0 {
		return files
	}
	var out []domain.FileChange
	for _, f := range files {
		if d, ok := r.digests[f.Path]; ok && d == f.Digest {
			continue
		}
		out = append(out, f)
	}
	return out
}

// writeCarried writes files (a patch's changes) into workRoot and records what
// it carried and skipped in res. A file whose base changed since is skipped.
func (e *Engine) writeCarried(workRoot string, files []domain.FileChange, res *carryResult) {
	for _, fc := range files {
		if stale := fsdiff.StaleBase(workRoot, []domain.FileChange{fc}); len(stale) > 0 {
			res.skipped = append(res.skipped, stale[0])
			continue
		}
		dest, err := security.ResolveWithin(workRoot, fc.Path)
		if err != nil {
			res.skipped = append(res.skipped, fmt.Sprintf("%s: %v", fc.Path, err))
			continue
		}
		if fc.IsDelete() {
			if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
				res.skipped = append(res.skipped, fmt.Sprintf("%s: %v", fc.Path, err))
				continue
			}
			res.carried = append(res.carried, fc.Path+" (deleted)")
			res.digests[fc.Path] = ""
			continue
		}
		content, err := e.contentBlobs().Get(fc.Digest)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(dest), 0o755)
		}
		if err == nil {
			err = os.WriteFile(dest, content, 0o644)
		}
		if err != nil {
			res.skipped = append(res.skipped, fmt.Sprintf("%s: %v", fc.Path, err))
			continue
		}
		res.carried = append(res.carried, fc.Path)
		res.digests[fc.Path] = fc.Digest
	}
}

// carriedFinding records on the change set what was carried from the stopped
// run and what was not.
func (e *Engine) carriedFinding(cs *domain.ChangeSet, res *carryResult) *domain.Finding {
	if res == nil || (len(res.carried) == 0 && len(res.skipped) == 0 && res.note == "") {
		return nil
	}
	var ev strings.Builder
	if len(res.carried) > 0 {
		fmt.Fprintf(&ev, "carried: %s\n", strings.Join(res.carried, ", "))
	}
	if len(res.skipped) > 0 {
		fmt.Fprintf(&ev, "not carried (the workspace changed there): %s\n", strings.Join(res.skipped, "; "))
	}
	if res.note != "" {
		fmt.Fprintf(&ev, "%s\n", res.note)
	}
	f := &domain.Finding{
		InitiativeID:   cs.InitiativeID,
		TargetType:     "change_set",
		TargetID:       cs.ID,
		Severity:       domain.SeverityObservation,
		Confidence:     domain.ConfidenceHigh,
		Category:       "carried_over",
		Finding:        fmt.Sprintf("This run continued from the stopped run: %s carried over.", countFiles(len(res.carried))),
		Evidence:       strings.TrimSpace(ev.String()),
		Impact:         "The carried files are part of this change set.",
		Recommendation: "Review them with the rest of the diff; use Start over next time to begin from the workspace instead.",
	}
	if res.from != "" {
		f.Finding = fmt.Sprintf("This fix round started from the previous attempt, %s: %s carried over.", res.from, countFiles(len(res.carried)))
		f.Recommendation = "Review them with the rest of the diff: this change set is the whole change against the workspace."
	}
	return f
}

// writeJSONAtomic writes v as JSON to path through a temp file and a rename,
// so a crash leaves the old file or the new one, never a torn one.
func writeJSONAtomic(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".partial-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
