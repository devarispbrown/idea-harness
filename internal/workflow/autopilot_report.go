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
	// TestCountDelta is nil: the harness does not measure the number of tests
	// before and after a release yet, and the report says so rather than
	// printing a zero.
	TestCountDelta *int `json:"test_count_delta"`
}

var exitCodeRe = regexp.MustCompile(`→ exit (-?\d+)`)

// fillReport adds the second half of the report to rep.
func (e *Engine) fillReport(ctx context.Context, initiativeID string, rep *AutopilotReport) error {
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
	if rep.Hotspots, err = e.reportHotspots(ctx, initiativeID); err != nil {
		return err
	}
	entries, err := e.apJournal(ctx, initiativeID)
	if err != nil {
		return err
	}
	rep.Merge = e.releaseMerge(ctx, ini, entries)
	items, err := e.inboxFor(ctx, ini, rep)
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
func (e *Engine) reportHotspots(ctx context.Context, initiativeID string) (ReportHotspots, error) {
	hs := ReportHotspots{Suppression: []string{}, Tamper: []string{}, ProtectedPaths: []string{}}
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return hs, err
	}
	st, err := e.apState(ctx, initiativeID)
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
		case strings.HasPrefix(f.Finding, tamperFindingLead) && !f.ResolvesBlocking() && live(cs):
			hs.Tamper = append(hs.Tamper, cs.HumanID+" verify tamper: "+oneLine(f.Evidence, 140))
		}
	}
	sort.Strings(hs.Suppression)
	sort.Strings(hs.Tamper)
	sort.Strings(hs.ProtectedPaths)
	return hs, nil
}

// releaseMerge folds the journal into how the release ended. nil means the
// run has not reached a decision about the branch.
func (e *Engine) releaseMerge(ctx context.Context, ini domain.Initiative, entries []apEntry) *ReleaseMerge {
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
		if release, merged := git.ReleaseBranchStatus(ctx, e.workspaceRoot, ini.GitBranch); release && merged {
			m = &ReleaseMerge{Merged: true}
		}
	}
	return m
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

// AutopilotWatchdog is the no-progress check: if the initiative's newest event
// is older than idle and no `autopilot.no_progress` has been journaled since
// it, it journals one. The daemon calls it for every initiative that has a
// driver running. It reports whether it fired.
func (e *Engine) AutopilotWatchdog(ctx context.Context, initiativeID string, now time.Time, idle time.Duration) (bool, error) {
	if idle <= 0 {
		idle = DefaultNoProgressAfter
	}
	var last time.Time
	var lastSeq int64
	noProgressSeq := int64(-1)
	since := int64(0)
	for {
		rows, err := e.db.ListEventsForInitiative(ctx, initiativeID, since, 500)
		if err != nil {
			return false, err
		}
		for _, r := range rows {
			since = r.Seq
			if r.EventType == apEvNoProgress {
				noProgressSeq = r.Seq
				continue
			}
			last, lastSeq = r.CreatedAt(), r.Seq
		}
		if len(rows) < 500 {
			break
		}
	}
	if lastSeq == 0 || now.Sub(last) < idle || noProgressSeq > lastSeq {
		return false, nil
	}
	e.apNotify(ctx, initiativeID, apEvNoProgress, apRecord{
		Why: fmt.Sprintf("nothing has changed for %d minutes while the run is working", int(now.Sub(last).Minutes())),
	})
	return true, nil
}
