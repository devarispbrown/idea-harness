package workflow

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// The inbox (milestone 10, S4): everything that waits for a person, in one list.

// InboxAction is a call that resolves an inbox item. Path is relative to the
// project (`/decisions/<id>/resolve`); the daemon adds `/api/v1/projects/<id>`.
type InboxAction struct {
	Label  string         `json:"label"`
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body"`
}

// InboxItem is one open thing that needs a person. ID is unique in the project:
// `<initiative id>:<kind>:<ref>`, for example `01HX…:decision:DEC-1`,
// `01HX…:parked:TASK-2`, `01HX…:manual:REQ-1#0` or `01HX…:release`.
type InboxItem struct {
	ID           string        `json:"id"`
	Kind         string        `json:"kind"`
	InitiativeID string        `json:"initiative_id"`
	Title        string        `json:"title"`
	Detail       string        `json:"detail"`
	Reason       string        `json:"reason"`
	CreatedAt    time.Time     `json:"created_at"`
	Actions      []InboxAction `json:"actions"`
}

// AnswerPlaceholder stands in an action's body for the text the person types.
const AnswerPlaceholder = "<answer>"

// Inbox lists every open item that needs a person, for one initiative or (when
// initiativeID is empty) the whole project, oldest first. It aggregates what
// the engine already tracks; nothing is stored. A failed initiative has one
// item, the failure with its retry, and a complete one only the criteria that
// still need a person and a release that waits.
func (e *Engine) Inbox(ctx context.Context, initiativeID string) ([]InboxItem, error) {
	var inis []domain.Initiative
	if initiativeID != "" {
		ini, err := e.db.GetInitiative(ctx, initiativeID)
		if err != nil {
			return nil, err
		}
		inis = append(inis, ini)
	} else {
		all, err := e.db.ListInitiatives(ctx)
		if err != nil {
			return nil, err
		}
		inis = all
	}
	out := []InboxItem{}
	for _, ini := range inis {
		if ini.Status == domain.InitiativeFailed {
			// Before the journal and the report are read: a failed run's item
			// needs neither.
			if it, ok := failedInboxItem(ini); ok {
				out = append(out, it)
			}
			continue
		}
		entries, err := e.apJournal(ctx, ini.ID)
		if err != nil {
			return nil, err
		}
		base, err := e.reportBaseFrom(ctx, ini.ID, entries)
		if err != nil {
			return nil, err
		}
		items, err := e.inboxFor(ctx, ini, base, entries, &relGit{e: e, ini: ini})
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// inboxFor is one initiative's items, from a report base and a journal that
// are already built (one request reads each once).
func (e *Engine) inboxFor(ctx context.Context, ini domain.Initiative, base *AutopilotReport, entries []apEntry, rg *relGit) ([]InboxItem, error) {
	items := []InboxItem{}
	if ini.Status == domain.InitiativeFailed {
		if it, ok := failedInboxItem(ini); ok {
			items = append(items, it)
		}
		return items, nil
	}
	finished := ini.Status == domain.InitiativeComplete
	ip := "/initiatives/" + ini.ID
	id := func(ref string) string { return ini.ID + ":" + ref }
	post := func(label, path string, body map[string]any) InboxAction {
		return InboxAction{Label: label, Method: "POST", Path: path, Body: body}
	}

	if !finished {
		decisions, err := e.db.ListDecisions(ctx, ini.ID)
		if err != nil {
			return nil, err
		}
		for _, d := range decisions {
			if d.Status != domain.DecisionOpen {
				continue
			}
			it := InboxItem{ID: id("decision:" + d.Code), Kind: "decision", InitiativeID: ini.ID,
				Title: d.Code + ": " + oneLine(d.Question, 140), Detail: d.Question, CreatedAt: d.CreatedAt}
			if d.Recommendation != "" {
				it.Detail += "\nRecommendation: " + d.Recommendation
			}
			path := "/decisions/" + d.ID + "/resolve"
			for _, opt := range d.Options {
				label := opt
				if opt == d.Recommendation {
					label += " (recommended)"
				}
				it.Actions = append(it.Actions, post(label, path, map[string]any{"resolution": opt}))
			}
			if len(d.Options) == 0 {
				if d.Recommendation != "" {
					it.Actions = append(it.Actions, post("Accept the recommendation", path, map[string]any{"resolution": d.Recommendation}))
				}
				it.Actions = append(it.Actions, post("Decide", path, map[string]any{"resolution": AnswerPlaceholder}))
			}
			items = append(items, it)
		}

		questions, err := e.db.ListQuestions(ctx, ini.ID)
		if err != nil {
			return nil, err
		}
		for _, q := range questions {
			if q.Status != domain.QuestionOpen {
				continue
			}
			items = append(items, InboxItem{ID: id("question:" + q.ID), Kind: "question", InitiativeID: ini.ID,
				Title: oneLine(q.Question, 140), Detail: q.Question, CreatedAt: q.CreatedAt,
				Actions: []InboxAction{post("Answer", "/questions/"+q.ID+"/answer", map[string]any{"answer": AnswerPlaceholder})}})
		}

		sets, err := e.db.ListChangeSets(ctx, ini.ID)
		if err != nil {
			return nil, err
		}
		csStatus := map[string]domain.ChangeSet{}
		for _, cs := range sets {
			csStatus[cs.ID] = cs
		}
		// Change sets awaiting a person's review (an initiative built by hand, or
		// a gate that was left on).
		for _, cs := range sets {
			if cs.Status != domain.ChangeSetReviewRequired {
				continue
			}
			rp := "/change-sets/" + cs.ID + "/review"
			items = append(items, InboxItem{ID: id("review:" + cs.HumanID), Kind: "change_set", InitiativeID: ini.ID,
				Title: cs.HumanID + " awaits review", Detail: "Review it with `idea approve " + cs.HumanID + "`.", CreatedAt: cs.CreatedAt,
				Actions: []InboxAction{
					post("Approve", rp, map[string]any{"verdict": "approved"}),
					post("Reject", rp, map[string]any{"verdict": "rejected"}),
				}})
		}
		findings, err := e.db.ListFindingsByInitiative(ctx, ini.ID)
		if err != nil {
			return nil, err
		}
		for _, f := range findings {
			if f.Advisory || !f.Severity.Blocking() || f.Disposition != "" || f.ResolvesBlocking() {
				continue
			}
			// Only findings that still hold something: on a change set that waits
			// for a decision, or on the PRD or plan of a parked initiative. A finding
			// on a change set that was rejected or superseded is history.
			if f.TargetType == "change_set" {
				if cs, ok := csStatus[f.TargetID]; !ok || (cs.Status != domain.ChangeSetReviewRequired && cs.Status != domain.ChangeSetConflicted && cs.Status != domain.ChangeSetApproved) {
					continue
				}
			} else if ini.Status != domain.InitiativeNeedsHumanJudgment {
				continue
			}
			reason := string(f.Code)
			if reason == "" {
				reason = f.Category
			}
			it := InboxItem{ID: id("finding:" + f.ID), Kind: "finding", InitiativeID: ini.ID,
				Title: reason + ": " + oneLine(f.Finding, 140), Detail: strings.TrimSpace(f.Finding + "\n" + f.Recommendation),
				Reason: reason, CreatedAt: f.CreatedAt}
			fp := "/findings/" + f.ID + "/disposition"
			it.Actions = append(it.Actions,
				post("Accept the risk", fp, map[string]any{"disposition": string(domain.DispositionAcceptedRisk)}),
				post("Reject the finding", fp, map[string]any{"disposition": string(domain.DispositionRejected)}))
			items = append(items, it)
		}

		st := apFold(entries)
		parkedAt := map[string]time.Time{}
		for _, en := range entries {
			if en.Type == apEvPark && en.Rec.Task != "" {
				parkedAt[en.Rec.Task] = en.At
			}
		}
		for _, p := range e.apParkedList(st) {
			items = append(items, InboxItem{ID: id("parked:" + p.Task), Kind: "parked_task", InitiativeID: ini.ID,
				Title: p.Task + " is parked: " + string(p.Reason), Detail: p.Why, Reason: string(p.Reason), CreatedAt: parkedAt[p.Task],
				Actions: []InboxAction{post("Give it one more round", ip+"/autopilot/resume", map[string]any{"task": p.Task})}})
		}
	}

	// Criteria that need a person. `POST .../verify` records a judgment for a
	// whole requirement, not for one criterion, so the action says so.
	for _, mc := range base.ManualCriteria {
		reqID, idx, _ := strings.Cut(mc.Key, ":")
		detail := mc.Text
		if mc.ManualReason != "" {
			detail += " (" + mc.ManualReason + ")"
		}
		title := mc.Requirement + " needs you: " + oneLine(mc.Text, 120)
		if strings.HasPrefix(mc.ManualReason, verifySkipPrefix) {
			// A command was written for this criterion and never ran; the title
			// is all `idea inbox` prints, so the reason goes there too.
			title += " (" + mc.ManualReason + ")"
		}
		items = append(items, InboxItem{ID: id("manual:" + mc.Requirement + "#" + idx), Kind: "manual_criterion", InitiativeID: ini.ID,
			Title: title, Detail: detail, CreatedAt: e.manualSince(ctx, reqID, mc.Key, ini.UpdatedAt),
			Actions: []InboxAction{
				post("Mark all criteria of "+mc.Requirement+" verified", ip+"/verify", map[string]any{"requirement": mc.Requirement, "pass": true}),
				post("Mark "+mc.Requirement+" failed", ip+"/verify", map[string]any{"requirement": mc.Requirement, "fail": true}),
			}})
	}

	// autopilot.prd_gate / plan_gate: the artifact passed its review and waits
	// for a person. Nothing else lists it -- no finding is open -- so without
	// this item the Inbox said "nothing needs you" while the run waited on you
	// (check 2026-12-01). Approving releases the driver; regenerating is on the
	// Define or Plan page, not here.
	if ini.Status == domain.InitiativeNeedsHumanJudgment {
		// Approving at a gate acknowledges the stale marks the person's own
		// answers left (Engine.AckStaleAtGate): say so on the item, so the
		// approval is an informed one. Read only at a gate.
		staleNote := func() string {
			if st, err := e.gateStaleItems(ctx, ini); err == nil && len(st) > 0 {
				return fmt.Sprintf("; approving also acknowledges the %d item(s) your answers here marked as possibly invalid", len(st))
			}
			return ""
		}
		switch ini.JudgmentReason {
		case domain.JudgmentPRDGate:
			// The daemon refuses to approve a PRD while a [NEEDS CLARIFICATION]
			// question is open, and prd_gate keeps those for the person. Offering
			// Approve then could only fail: say what comes first instead.
			detail, actions := apGateWhy(ini.JudgmentReason)+staleNote(), []InboxAction{post("Approve the PRD", ip+"/approve", map[string]any{})}
			if n := e.openClarifications(ctx, ini.ID); n > 0 {
				detail += fmt.Sprintf("; first answer the %d open question(s) flagged [NEEDS CLARIFICATION], listed in this inbox", n)
				actions = []InboxAction{}
			}
			items = append(items, InboxItem{ID: id("approval:PRD"), Kind: "approval", InitiativeID: ini.ID,
				Title: "The PRD is ready for your approval", Detail: detail,
				Reason: string(ini.JudgmentReason), CreatedAt: ini.UpdatedAt, Actions: actions})
		case domain.JudgmentVerification:
			// A requirement was failed after the initiative was complete. Nothing
			// else lists it, and the way on is a verdict on that requirement.
			reqs, err := e.db.ListRequirements(ctx, ini.ID)
			if err != nil {
				return nil, err
			}
			for _, r := range reqs {
				if r.Status != domain.RequirementFailed {
					continue
				}
				items = append(items, InboxItem{ID: id("verification:" + r.Code), Kind: "verification", InitiativeID: ini.ID,
					Title: r.Code + " was marked failed: " + oneLine(r.Statement, 120), Reason: string(ini.JudgmentReason), CreatedAt: ini.UpdatedAt,
					Detail: "A requirement was failed after the initiative completed. Fix it and re-verify, or waive it: `idea verify " + r.Code + " --pass|--waive`",
					Actions: []InboxAction{
						post("Mark "+r.Code+" verified", ip+"/verify", map[string]any{"requirement": r.Code, "pass": true}),
						post("Waive "+r.Code, ip+"/verify", map[string]any{"requirement": r.Code, "waived": true}),
					}})
			}
		case domain.JudgmentBudget:
			// The run stopped at its spending cap. Raising the cap resumes it by
			// itself (PUT .../budget); that call takes a number, which an inbox
			// action cannot carry, so the item names the command instead.
			detail := "the run stopped at its spending cap"
			if b, err := e.BudgetStatus(ctx, ini.ID); err == nil && b.CapUSD != nil {
				detail = fmt.Sprintf("the run stopped at its spending cap ($%.2f of $%.2f spent)", b.SpentUSD, *b.CapUSD)
			}
			items = append(items, InboxItem{ID: id("budget"), Kind: "budget", InitiativeID: ini.ID,
				Title: "Stopped at the spending cap", Reason: string(ini.JudgmentReason), CreatedAt: ini.UpdatedAt,
				Detail:  detail + "; raise the cap with `idea budget " + ini.ID + " --set <usd>` and the run continues",
				Actions: []InboxAction{}})
		case domain.JudgmentPlanGate:
			items = append(items, InboxItem{ID: id("approval:PLAN"), Kind: "approval", InitiativeID: ini.ID,
				Title: "The plan is ready for your approval", Detail: apGateWhy(ini.JudgmentReason) + staleNote(),
				Reason: string(ini.JudgmentReason), CreatedAt: ini.UpdatedAt,
				Actions: []InboxAction{post("Approve the plan", ip+"/approve-plan", map[string]any{})}})
		}
	}

	if why, at, ok := e.releaseWaiting(ctx, ini, entries, rg); ok {
		// No discard here: a release that waits is not merged, and discard
		// refuses an unmerged branch, so the action could only fail.
		items = append(items, InboxItem{ID: id("release"), Kind: "release", InitiativeID: ini.ID,
			Title: "Release " + ini.GitBranch + " is ready to merge", Detail: why, CreatedAt: at,
			Actions: []InboxAction{
				post("Merge into the start branch", ip+"/release/approve", map[string]any{"pr": false}),
				post("Open a pull request", ip+"/release/approve", map[string]any{"pr": true}),
			}})
	}
	return items, nil
}

// inboxFailedMaxAge is how long a failed run stays in the inbox. A failure
// nobody retried for two weeks is history, not something waiting on a person;
// `idea run --retry` still works on it.
const inboxFailedMaxAge = 14 * 24 * time.Hour

// failedInboxItem is the item for a run that failed outright: the reason and a
// retry. It reports false once the failure is older than inboxFailedMaxAge.
func failedInboxItem(ini domain.Initiative) (InboxItem, bool) {
	if !ini.UpdatedAt.IsZero() && time.Since(ini.UpdatedAt) > inboxFailedMaxAge {
		return InboxItem{}, false
	}
	why := ini.FailureReason
	if why == "" {
		why = "the initiative failed; `idea logs` has the details"
	}
	return InboxItem{ID: ini.ID + ":failed", Kind: "failed", InitiativeID: ini.ID,
		Title: "The run failed: " + oneLine(why, 140), Detail: why + "\nRetrying runs the initiative again (`idea run --retry`).",
		Reason: "failed", CreatedAt: ini.UpdatedAt,
		Actions: []InboxAction{{Label: "Retry the run", Method: "POST", Path: "/initiatives/" + ini.ID + "/retry", Body: map[string]any{}}}}, true
}

// manualSince is when a criterion started waiting for a person: the time of its
// newest needs_manual evidence.
func (e *Engine) manualSince(ctx context.Context, requirementID, key string, fallback time.Time) time.Time {
	evs, err := e.db.ListEvidenceByRequirement(ctx, requirementID)
	if err != nil {
		return fallback
	}
	at := fallback
	for _, ev := range evs {
		if ev.CriterionKey == key && ev.Status == domain.VerificationNeedsManual {
			at = ev.CreatedAt
		}
	}
	return at
}

// releaseWaiting reports whether a finished release's branch waits for a
// person: autopilot.release_gate is on, or the automatic merge was skipped. It
// returns why, and since when.
func (e *Engine) releaseWaiting(ctx context.Context, ini domain.Initiative, entries []apEntry, rg *relGit) (string, time.Time, bool) {
	if ini.Status != domain.InitiativeComplete || !strings.HasPrefix(ini.GitBranch, "idea/") || e.workspaceRoot == "" {
		return "", time.Time{}, false
	}
	release, merged := rg.status(ctx)
	if !release || merged {
		return "", time.Time{}, false
	}
	m := e.releaseMerge(ctx, ini, entries, rg)
	if m != nil && m.Merged {
		return "", time.Time{}, false
	}
	at := ini.UpdatedAt
	for _, en := range entries {
		if en.Type == apEvMergeSkip || en.Type == apEvComplete {
			at = en.At
		}
	}
	if m != nil && m.SkippedReason != "" {
		return "the automatic merge was skipped: " + m.SkippedReason, at, true
	}
	if e.snapshotConfig().cfg.Autopilot.ReleaseGate {
		return "autopilot.release_gate is on, so the release waits for your approval", at, true
	}
	return "", time.Time{}, false
}

// releasePending reports whether a complete initiative's release branch waits
// for a person: the inbox's release item, as a yes/no for /next.
func (e *Engine) releasePending(ctx context.Context, ini domain.Initiative) bool {
	if ini.Status != domain.InitiativeComplete || !strings.HasPrefix(ini.GitBranch, "idea/") {
		return false
	}
	entries, err := e.apJournal(ctx, ini.ID)
	if err != nil {
		return false
	}
	_, _, ok := e.releaseWaiting(ctx, ini, entries, &relGit{e: e, ini: ini})
	return ok
}

// openClarifications counts the initiative's open questions flagged [NEEDS
// CLARIFICATION]: while any is open the daemon refuses to approve the PRD.
// A read error counts as none, so the item keeps its action and the daemon's
// own refusal still explains itself.
func (e *Engine) openClarifications(ctx context.Context, initiativeID string) int {
	qs, err := e.db.ListQuestions(ctx, initiativeID)
	if err != nil {
		return 0
	}
	n := 0
	for _, q := range qs {
		if q.Status == domain.QuestionOpen && q.NeedsClarification {
			n++
		}
	}
	return n
}
