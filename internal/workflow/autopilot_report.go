package workflow

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/review"
)

// The run report, the status read behind `idea watch`, and the notification
// events (milestone 10, S4). The report is a fold of the journal and the run
// records, like AutopilotReport's first half; this file adds what a reviewer
// reads first: per requirement and criterion what was proved and how, the
// hotspots, how the release ended, and what still waits for a person.

// ReleaseMerge is how a release branch ended: merged into the branch it
// started from, or left where it is, with the reason.
type ReleaseMerge struct {
	Merged        bool   `json:"merged"`
	SkippedReason string `json:"skipped_reason"`
	MergeSHA      string `json:"merge_sha"`
}

// ReportCriterion is one acceptance criterion in the report.
type ReportCriterion struct {
	Key  string `json:"key"`
	Text string `json:"text"`
	// Status is pass, fail, needs_you, waived or unverified.
	Status string `json:"status"`
	// Command is the criterion's verify command, empty for a manual one.
	Command string `json:"command"`
	// ExitCode is the command's exit code when it ran, nil otherwise.
	ExitCode     *int   `json:"exit_code"`
	ManualReason string `json:"manual_reason"`
	// LastRun is the newest change set's run of the verify command when no
	// evidence has been recorded for the criterion yet (evidence is recorded
	// only when a change set is applied), so a run that parked still shows
	// what passed, what failed and why. Nil when it never ran.
	LastRun *ReportLastRun `json:"last_run,omitempty"`
}

// ReportLastRun is one change set's run of a criterion's verify command.
type ReportLastRun struct {
	// Command is what ran; the report shows a run only next to the same
	// command, so a criterion rewritten by a PRD revision shows "not run"
	// until its new command runs.
	Command   string `json:"-"`
	ChangeSet string `json:"change_set"`
	Passed    bool   `json:"passed"`
	ExitCode  int    `json:"exit_code"`
	// Line is the output line that best says why it failed; empty on a pass.
	Line string `json:"line"`
}

// ReportRequirement is one requirement with its criteria.
type ReportRequirement struct {
	Code string `json:"code"`
	// Title is the requirement's statement, cut to one line.
	Title string `json:"title"`
	// Status is verified, failed, needs_you or pending.
	Status   string            `json:"status"`
	Criteria []ReportCriterion `json:"criteria"`
}

// ReportHotspots is what a reviewer should read first.
type ReportHotspots struct {
	Suppression    []string `json:"suppression"`
	Tamper         []string `json:"tamper"`
	ProtectedPaths []string `json:"protected_paths"`
	// WeakVerify lists criteria whose frozen verify command the reviewer found
	// does not check what the criterion says, and verify_hollow doubts raised
	// after a task's one verify_hollow round. Advisory: they never blocked a task.
	WeakVerify []string `json:"weak_verify"`
	// TestCountDelta is test functions added minus test functions removed
	// across the release's applied change sets (review.TestCountDelta). It is
	// nil when nothing was applied, or when a test file's content before or
	// after a change set could not be read: the report says "not measured"
	// rather than printing a guess.
	TestCountDelta *int `json:"test_count_delta"`
}

var exitCodeRe = regexp.MustCompile(`→ exit (-?\d+)`)

// fillReport adds the second half of the report to rep.
func (e *Engine) fillReport(ctx context.Context, initiativeID string, rep *AutopilotReport, entries []apEntry) error {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return err
	}
	rep.Branch = ini.GitBranch
	if ini.GitBranch != "" && e.workspaceRoot != "" {
		rep.StartBranch = git.ReleaseStartBranch(ctx, e.workspaceRoot, ini.GitBranch)
	}
	if rep.Requirements, err = e.reportRequirements(ctx, initiativeID); err != nil {
		return err
	}
	if rep.Hotspots, err = e.reportHotspots(ctx, initiativeID, apFold(entries)); err != nil {
		return err
	}
	if rep.Hotspots.TestCountDelta, err = e.releaseTestCountDelta(ctx, initiativeID); err != nil {
		return err
	}
	rep.TestCountDelta = rep.Hotspots.TestCountDelta
	rg := &relGit{e: e, ini: ini}
	rep.Merge = e.releaseMerge(ctx, ini, entries, rg)
	items, err := e.inboxFor(ctx, ini, rep, entries, rg)
	if err != nil {
		return err
	}
	rep.InboxCount = len(items)
	rep.Demo = e.IsDemo()
	rep.CommitsUnsigned = true
	rep.Summary = reportSummary(rep)
	return nil
}

// IsDemo reports whether the project's default model is the built-in demo
// provider, so every report says DEMO and nobody reads synthetic output as the
// work of a model.
func (e *Engine) IsDemo() bool {
	cfg := e.snapshotConfig().cfg
	if p, _ := config.ParseModelSpec(cfg.DefaultModel); p != "" {
		return p == demoModelSpec
	}
	return len(cfg.Providers) == 0
}

func (e *Engine) reportRequirements(ctx context.Context, initiativeID string) ([]ReportRequirement, error) {
	reqs, err := e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	lastRuns, err := e.latestVerifyRuns(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	out := []ReportRequirement{}
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved || r.SupersededBy != "" {
			continue
		}
		evs, err := e.db.ListEvidenceByRequirement(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		latest := map[string]domain.VerificationEvidence{}
		for _, ev := range evs { // oldest first: the last write is the newest
			latest[ev.CriterionKey] = ev
		}
		rr := ReportRequirement{Code: r.Code, Title: oneLine(r.Statement, 100), Criteria: []ReportCriterion{}}
		skipped := e.verifySkipNotes(ctx, r)
		failed, needsYou := r.Status == domain.RequirementFailed, false
		pass := 0
		for i, ac := range r.AcceptanceCriteria {
			key := domain.CriterionKey(r.ID, i)
			rc := ReportCriterion{
				Key:          key,
				Text:         strings.TrimSpace(ac.Metric + " " + ac.Target + " " + ac.Condition),
				ManualReason: ac.ManualReason,
			}
			if ac.MachineCheckable() {
				rc.Command = strings.TrimSpace(ac.Verify)
			}
			ev, has := latest[key]
			switch {
			case !has:
				rc.Status = "unverified"
				if lr, ok := lastRuns[key]; ok && rc.Command != "" && strings.TrimSpace(lr.Command) == rc.Command {
					rc.LastRun = &lr
				}
			case ev.Status == domain.VerificationPass:
				rc.Status = "pass"
				pass++
			case ev.Status == domain.VerificationFail:
				rc.Status = "fail"
				failed = true
			case ev.Status == domain.VerificationWaived:
				rc.Status = "waived"
				pass++
			default:
				rc.Status = "needs_you"
				needsYou = true
				if rc.ManualReason == "" && rc.Command != "" {
					rc.ManualReason = skipped[key]
				}
			}
			if has && rc.Command != "" {
				if m := exitCodeRe.FindStringSubmatch(ev.Note); m != nil {
					if n, err := strconv.Atoi(m[1]); err == nil {
						rc.ExitCode = &n
					}
				} else if ev.Status == domain.VerificationPass && ev.VerifiedBy == verifiedByAutopilot {
					zero := 0
					rc.ExitCode = &zero
				}
			}
			rr.Criteria = append(rr.Criteria, rc)
		}
		// Under autopilot a requirement whose open criteria all need a person
		// counts as verified for the gate (S3), but it is not done: the report
		// says "needs you", whatever the requirement's own status is.
		switch {
		case r.Status == domain.RequirementWaived:
			rr.Status = "verified"
		case failed:
			rr.Status = "failed"
		case needsYou:
			rr.Status = "needs_you"
		case r.Status == domain.RequirementVerified, len(r.AcceptanceCriteria) > 0 && pass == len(r.AcceptanceCriteria):
			rr.Status = "verified"
		default:
			rr.Status = "pending"
		}
		out = append(out, rr)
	}
	return out, nil
}

// reportHotspots lists what a reviewer should read first: suppression and
// tamper findings that are still open at the end, and the files the release
// changed that run by themselves. A finding is "open at the end" when its
// change set was applied, or is the newest of a task autopilot parked, and
// nothing resolved it.
func (e *Engine) reportHotspots(ctx context.Context, initiativeID string, st apState) (ReportHotspots, error) {
	hs := ReportHotspots{Suppression: []string{}, Tamper: []string{}, ProtectedPaths: []string{}, WeakVerify: []string{}}
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return hs, err
	}
	newest := map[string]domain.ChangeSet{}
	byID := map[string]domain.ChangeSet{}
	for _, cs := range sets {
		byID[cs.ID] = cs
		if cur, ok := newest[cs.TaskID]; !ok || domain.NewerChangeSetInScanOrder(cs, cur) {
			newest[cs.TaskID] = cs
		}
	}
	live := func(cs domain.ChangeSet) bool {
		if cs.Status == domain.ChangeSetApplied {
			return true
		}
		t := st.Tasks[cs.TaskID]
		return t != nil && t.Parked && newest[cs.TaskID].ID == cs.ID
	}
	findings, err := e.db.ListFindingsByInitiative(ctx, initiativeID)
	if err != nil {
		return hs, err
	}
	seen := map[string]bool{}
	for _, f := range findings {
		if f.TargetType != "change_set" {
			continue
		}
		cs, ok := byID[f.TargetID]
		if !ok {
			continue
		}
		line := fmt.Sprintf("%s %s: %s", cs.HumanID, f.Category, oneLine(f.Finding, 140))
		switch {
		case f.Category == "protected_path":
			if cs.Status == domain.ChangeSetApplied {
				for _, l := range strings.Split(f.Evidence, "\n") {
					if l = strings.TrimSpace(l); l != "" && !seen[l] {
						seen[l] = true
						hs.ProtectedPaths = append(hs.ProtectedPaths, l)
					}
				}
			}
		case f.Category == "suppression" && !f.Advisory && !f.ResolvesBlocking() && live(cs):
			hs.Suppression = append(hs.Suppression, line)
		case f.Category == "verify_hollow" && f.Advisory && live(cs):
			if l := cs.HumanID + " test may be weak: " + oneLine(f.Finding, 140); !seen[l] {
				seen[l] = true
				hs.WeakVerify = append(hs.WeakVerify, l)
			}
		case f.Category == categoryVerifyWeakCommand && live(cs):
			if l := cs.HumanID + " weak verify command: " + oneLine(f.Finding, 140); !seen[l] {
				seen[l] = true
				hs.WeakVerify = append(hs.WeakVerify, l)
			}
		case strings.HasPrefix(f.Finding, tamperFindingLead) && !f.ResolvesBlocking() && live(cs):
			hs.Tamper = append(hs.Tamper, cs.HumanID+" verify tamper: "+oneLine(f.Evidence, 140))
		}
	}
	sort.Strings(hs.Suppression)
	sort.Strings(hs.Tamper)
	sort.Strings(hs.ProtectedPaths)
	sort.Strings(hs.WeakVerify)
	return hs, nil
}

// releaseMerge folds the journal into how the release ended. nil means the
// run has not reached a decision about the branch.
func (e *Engine) releaseMerge(ctx context.Context, ini domain.Initiative, entries []apEntry, rg *relGit) *ReleaseMerge {
	var m *ReleaseMerge
	for _, en := range entries {
		switch en.Type {
		case apEvMerged:
			m = &ReleaseMerge{Merged: true, MergeSHA: en.Rec.MergeSHA}
		case apEvMergeSkip:
			m = &ReleaseMerge{SkippedReason: en.Rec.Why}
		}
	}
	if (m == nil || !m.Merged) && strings.HasPrefix(ini.GitBranch, "idea/") && e.workspaceRoot != "" {
		// Merged by hand (or by a restart that lost the event): git knows.
		if release, merged := rg.status(ctx); release && merged {
			m = &ReleaseMerge{Merged: true}
		}
	}
	return m
}

// relGit asks git about one initiative's release branch at most once per
// request: the status read, the report and the inbox all want the answer.
type relGit struct {
	e       *Engine
	ini     domain.Initiative
	done    bool
	release bool
	merged  bool
}

func (r *relGit) status(ctx context.Context) (release, merged bool) {
	if !r.done {
		r.done = true
		if strings.HasPrefix(r.ini.GitBranch, "idea/") && r.e.workspaceRoot != "" {
			r.release, r.merged = git.ReleaseBranchStatus(ctx, r.e.workspaceRoot, r.ini.GitBranch)
		}
	}
	return r.release, r.merged
}

// reportSummary is the report in one line.
func reportSummary(rep *AutopilotReport) string {
	verified, needs, failed := 0, 0, 0
	for _, r := range rep.Requirements {
		switch r.Status {
		case "verified":
			verified++
		case "needs_you":
			needs++
		case "failed":
			failed++
		}
	}
	parts := []string{fmt.Sprintf("%d of %d requirements verified", verified, len(rep.Requirements))}
	if needs > 0 {
		parts = append(parts, fmt.Sprintf("%d need you", needs))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if n := len(rep.Parked); n > 0 {
		parts = append(parts, fmt.Sprintf("%d task(s) parked", n))
	}
	parts = append(parts, fmt.Sprintf("%d commit(s)", len(rep.Commits)))
	spend := fmt.Sprintf("$%.2f measured", rep.SpendUSD)
	if rep.UnmeasuredAgentMinutes > 0 {
		spend += fmt.Sprintf(" + %.0f unmeasured agent min", rep.UnmeasuredAgentMinutes)
	}
	parts = append(parts, spend)
	switch {
	case rep.Merge != nil && rep.Merge.Merged:
		parts = append(parts, "merged"+orEmpty(" into ", rep.StartBranch))
	case rep.Merge != nil && rep.Merge.SkippedReason != "":
		parts = append(parts, "not merged: "+rep.Merge.SkippedReason)
	case rep.Branch != "":
		parts = append(parts, "branch "+rep.Branch)
	}
	if rep.Demo {
		parts = append([]string{"DEMO (synthetic output)"}, parts...)
	}
	return strings.Join(parts, "; ")
}

func orEmpty(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}

// Notifications ---------------------------------------------------------------

// apParkEvent is the notification a park announces: a spending cap is
// `autopilot.cap_hit`, anything else that needs a person is
// `autopilot.escalated`.
func apParkEvent(reason domain.JudgmentReason) string {
	switch reason {
	case domain.JudgmentCapHit, domain.JudgmentBudget:
		return apEvCapHit
	}
	return apEvEscalated
}

// apNotify journals one of the §4.7 events, with the report in one line and the
// number of items that wait for a person, so a notification says what the
// person is being asked to look at. A notification that repeats the one before
// it with nothing in between (the driver was not restarted, nothing was
// resolved) is not sent twice.
func (e *Engine) apNotify(ctx context.Context, initiativeID, eventType string, rec apRecord) {
	ctx = context.WithoutCancel(ctx)
	entries, err := e.apJournal(ctx, initiativeID)
	if err == nil {
		for i := len(entries) - 1; i >= 0; i-- {
			en := entries[i]
			if en.Type == apEvStarted || en.Type == apEvResumed || en.Type == apEvUnpark {
				break
			}
			if en.Type == eventType && en.Rec.Task == rec.Task && en.Rec.Reason == rec.Reason && en.Rec.Why == rec.Why {
				return
			}
		}
	}
	if rep, err := e.AutopilotReport(ctx, initiativeID); err == nil {
		rec.Summary, rec.Inbox = rep.Summary, rep.InboxCount
	}
	e.apAppend(ctx, initiativeID, eventType, rec)
}

// DefaultNoProgressAfter is how long a running run may go without any state
// change before it is reported as stuck.
const DefaultNoProgressAfter = 15 * time.Minute

// Watchdog is the no-progress check: if the initiative's newest event
// is older than idle and no `autopilot.no_progress` has been journaled since
// it, it journals one. The daemon calls it for every initiative that has a
// driver running. It reports whether it fired.
//
// It keeps a cursor: each check reads only the events after the last one it
// saw, not the whole log. A running initiative (a step holds its claim: the
// agent is working, or a check is running) counts as progress however quiet
// the log is, so a long silent check never fires it.
type Watchdog struct {
	e     *Engine
	id    string
	since int64
	last  time.Time
	fired bool
}

// NewWatchdog starts watching an initiative from now.
func (e *Engine) NewWatchdog(initiativeID string, now time.Time) *Watchdog {
	return &Watchdog{e: e, id: initiativeID, last: now}
}

// Check looks for a stall as of now and journals autopilot.no_progress once
// per stall. It reports whether it fired.
func (w *Watchdog) Check(ctx context.Context, now time.Time, idle time.Duration) (bool, error) {
	if idle <= 0 {
		idle = DefaultNoProgressAfter
	}
	for {
		rows, err := w.e.db.ListEventsForInitiative(ctx, w.id, w.since, 500)
		if err != nil {
			return false, err
		}
		for _, r := range rows {
			w.since = r.Seq
			if r.EventType == apEvNoProgress {
				continue
			}
			w.last, w.fired = r.CreatedAt(), false
		}
		if len(rows) < 500 {
			break
		}
	}
	if ini, err := w.e.db.GetInitiative(ctx, w.id); err == nil && ini.Status == domain.InitiativeRunning {
		w.last, w.fired = now, false
	}
	if w.fired || now.Sub(w.last) < idle {
		return false, nil
	}
	w.fired = true
	w.e.apNotify(ctx, w.id, apEvNoProgress, apRecord{
		Why: fmt.Sprintf("nothing has changed for %d minutes while the run is working", int(now.Sub(w.last).Minutes())),
	})
	return true, nil
}

// latestVerifyRuns is, per criterion key, the newest change set's run of its
// verify command, among change sets whose check phase recorded results.
func (e *Engine) latestVerifyRuns(ctx context.Context, initiativeID string) (map[string]ReportLastRun, error) {
	sets, err := e.db.ListChangeSets(ctx, initiativeID) // oldest first
	if err != nil {
		return nil, err
	}
	out := map[string]ReportLastRun{}
	for _, cs := range sets {
		results, _, err := e.verifyResultsFor(ctx, cs.ID)
		if err != nil {
			// One unreadable record must not take the whole report down.
			if e.log != nil {
				e.log.Warn("report: could not read verify results", "change_set", cs.HumanID, "error", err)
			}
			continue
		}
		for key, r := range results {
			if !r.Ran {
				continue
			}
			lr := ReportLastRun{Command: r.Command, ChangeSet: cs.HumanID, Passed: r.Passed, ExitCode: r.ExitCode}
			if !r.Passed {
				lr.Line = failureLine(r.Tail)
			}
			out[key] = lr // a newer change set overwrites an older one
		}
	}
	return out, nil
}

// releaseTestCountDelta sums review.TestCountDelta over the initiative's
// applied change sets. Each applied set's base is the tree the sets before it
// left, so the sum is the release's net change. nil when nothing was applied,
// or when any test file's content could not be read (a patch, a post-image
// withheld by the secret sweep, or a base no longer in the blob store).
func (e *Engine) releaseTestCountDelta(ctx context.Context, initiativeID string) (*int, error) {
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if e.contentBlobs() == nil {
		return nil, nil
	}
	readPost := func(fc domain.FileChange) (string, bool) {
		if fc.RedactedDigest != "" {
			return "", false
		}
		d, err := e.contentBlobs().Get(fc.Digest)
		return string(d), err == nil
	}
	readBase := func(fc domain.FileChange) (string, bool) {
		d, ok := e.rawBaseContent(fc)
		return string(d), ok
	}
	total, applied := 0, false
	for i := range sets {
		if sets[i].Status != domain.ChangeSetApplied {
			continue
		}
		applied = true
		patch, err := e.loadPatch(&sets[i])
		if err != nil {
			return nil, nil
		}
		// Only test files are read: the report is rebuilt on every status poll.
		var tests []domain.FileChange
		for _, fc := range patch.Files {
			if review.IsTestFile(fc.Path) {
				tests = append(tests, fc)
			}
		}
		d, known := review.TestCountDelta(suppressionInputs(tests, readPost, readBase))
		if !known {
			return nil, nil
		}
		total += d
	}
	if !applied {
		return nil, nil
	}
	return &total, nil
}
