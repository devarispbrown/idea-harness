package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// recordAutomatedEvidence records the verification_engineer's deterministic
// output when a change set is applied. The checks passed (or the change set
// would have been rejected), but what that says about each acceptance criterion
// depends on the criterion:
//
//   - a criterion whose verify command ran in the check phase and exited 0 gets
//     `pass` evidence, VerifiedBy "autopilot", and a Note of the form
//     "<cmd> → exit <n>: <last 20 lines, redacted>". A machine's pass is
//     evidence like a human's: VerifyInitiative counts either;
//   - every other criterion -- no verify command, verify_kind manual, or a
//     command with no recorded pass -- needs a human or a real measurement
//     (§70), so it gets `needs_manual`, which makes the pending state explicit,
//     traceable, and surfaced by the verify command instead of silently absent.
//     needs_manual is never promoted to a pass automatically.
func (e *Engine) recordAutomatedEvidence(ctx context.Context, cs *domain.ChangeSet) error {
	reqs, err := e.implementedRequirements(ctx, cs)
	if err != nil {
		return err
	}
	if len(reqs) == 0 {
		return nil
	}
	results, resultsDigest, err := e.verifyResultsFor(ctx, cs.ID)
	if err != nil {
		return err
	}
	skipNote := e.verifySkipNote(cs.InitiativeID)
	for _, req := range reqs {
		for i := range req.AcceptanceCriteria {
			key := domain.CriterionKey(req.ID, i)
			ev := &domain.VerificationEvidence{
				InitiativeID:  cs.InitiativeID,
				RequirementID: req.ID,
				CriterionKey:  key,
				Kind:          domain.VerificationAcceptance,
				Status:        domain.VerificationNeedsManual,
				VerifiedBy:    "verification_engineer",
				Note:          "change set " + cs.HumanID + " applied; criterion needs manual verification",
			}
			// A criterion declared manual stays manual even if a result exists
			// for it (a command frozen before it was re-marked): someone said no
			// command decides it.
			if r, ok := results[key]; ok && r.Ran && !req.AcceptanceCriteria[i].DeclaredManual() {
				switch {
				case r.Passed && r.Trusted:
					ev.Status = domain.VerificationPass
					ev.VerifiedBy = verifiedByAutopilot
					ev.Note = e.verifyEvidenceNote(r)
					ev.EvidenceDigest = resultsDigest
				case !r.Passed:
					// The command failed and the change set was applied anyway (a
					// human signed the finding off): the failure is the record, not
					// "needs a person to look".
					ev.Status = domain.VerificationFail
					ev.VerifiedBy = verifiedByAutopilot
					ev.Note = e.verifyEvidenceNote(r)
					ev.EvidenceDigest = resultsDigest
				}
				// A pass of a command no plan approval froze stays needs_manual.
			} else if skipNote != "" && req.AcceptanceCriteria[i].MachineCheckable() {
				// The command was never run because the sandbox has no image. Say
				// so in the evidence, so the run report, the inbox and
				// `idea release show` can tell this from a criterion that is
				// manual by nature.
				ev.Note = skipNote
			}
			if err := e.db.CreateVerificationEvidence(ctx, ev); err != nil {
				return err
			}
		}
	}
	return nil
}

// verifySkipPrefix starts the evidence note, and the manual reason shown to a
// person, of a criterion whose verify command was not run for want of a sandbox
// image.
const verifySkipPrefix = "verify skipped: "

// verifySkipNote is the exact, actionable reason verify commands were not run
// ("" when the project has an image to run them in). It is stored as the note of
// the criterion's needs_manual evidence.
func (e *Engine) verifySkipNote(initiativeID string) string {
	if e.cfg.Check.Image != "" {
		return ""
	}
	derived, evidence := detectToolchainImage(e.rootFor(initiativeID))
	if derived != "" {
		return ""
	}
	if strings.HasPrefix(evidence, "ambiguous toolchain") {
		return verifySkipPrefix + evidence + "; set check.image"
	}
	return verifySkipPrefix + "no toolchain detected; set check.image"
}

// verifySkipNotes maps the key of each of r's criteria whose newest evidence
// records a skipped verify command to that reason.
func (e *Engine) verifySkipNotes(ctx context.Context, r domain.Requirement) map[string]string {
	evs, err := e.db.ListEvidenceByRequirement(ctx, r.ID)
	if err != nil {
		return nil
	}
	latest := map[string]domain.VerificationEvidence{}
	for _, ev := range evs { // oldest first
		latest[ev.CriterionKey] = ev
	}
	out := map[string]string{}
	for k, ev := range latest {
		if ev.Status == domain.VerificationNeedsManual && strings.HasPrefix(ev.Note, verifySkipPrefix) {
			out[k] = ev.Note
		}
	}
	return out
}

// liveRequirementCodes lists the initiative's current (not removed, not
// superseded) requirement codes, comma separated, for error messages that
// would otherwise leave a person guessing which codes exist after a PRD
// revision renumbered them. Empty when the list cannot be read.
func (e *Engine) liveRequirementCodes(ctx context.Context, initiativeID string) string {
	reqs, err := e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return ""
	}
	var codes []string
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved || r.SupersededBy != "" {
			continue
		}
		codes = append(codes, r.Code)
	}
	return strings.Join(codes, ", ")
}

// Coverage is a per-requirement verification-coverage summary (§70).
type Coverage struct {
	Code        string `json:"code"`
	Pass        int    `json:"pass"`
	Total       int    `json:"total"`
	NeedsManual int    `json:"needs_manual"`
	Status      string `json:"status"`
}

// Coverage computes the verification coverage for each requirement of an
// initiative (pass criteria / total criteria, plus how many still need a human).
// The requirement's status is surfaced so consumers can distinguish waived and
// failed (neither of which is "needs manual sign-off") from genuinely pending.
func (e *Engine) Coverage(ctx context.Context, initiativeID string) ([]Coverage, error) {
	reqs, err := e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	out := make([]Coverage, 0, len(reqs))
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved {
			continue
		}
		passed, err := e.db.PassedCriterionKeys(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		total := len(r.AcceptanceCriteria)
		pass := 0
		for i := range r.AcceptanceCriteria {
			if passed[domain.CriterionKey(r.ID, i)] {
				pass++
			}
		}
		needsManual := total - pass
		if r.Status == domain.RequirementWaived {
			needsManual = 0 // waived is out of scope, not waiting on a human
		}
		out = append(out, Coverage{
			Code:        r.Code,
			Pass:        pass,
			Total:       total,
			NeedsManual: needsManual,
			Status:      string(r.Status),
		})
	}
	return out, nil
}

// RecordHumanEvidence records a human judgment (pass/fail/waived) for every
// acceptance criterion of a requirement (§70, review B10), then applies the
// requirement-level disposition: pass leaves the status for VerifyInitiative to
// mark verified; fail marks it failed; waived marks it waived. This is the human
// sign-off path — UX/security criteria that the deterministic verifier marks
// needs_manual are cleared here by a human actor, never by a model.
func (e *Engine) RecordHumanEvidence(ctx context.Context, initiativeID, requirementRef string, status domain.VerificationStatus, note, actor string) error {
	if actor == "" {
		actor = store.HumanActor
	}
	switch status {
	case domain.VerificationPass, domain.VerificationFail, domain.VerificationWaived:
	default:
		return fmt.Errorf("workflow: invalid human verification status %q", status)
	}
	r, err := e.db.GetRequirementByRef(ctx, initiativeID, requirementRef)
	if err != nil {
		return err
	}
	if len(r.AcceptanceCriteria) == 0 {
		return fmt.Errorf("workflow: requirement %q has no acceptance criteria to verify", requirementRef)
	}
	// Reject invalid source states BEFORE writing any evidence, so a human
	// judgment can never orphan evidence rows on a requirement that is not
	// approvable (draft/removed).
	switch r.Status {
	case domain.RequirementApproved, domain.RequirementVerified, domain.RequirementFailed, domain.RequirementWaived:
	default:
		msg := fmt.Sprintf("requirement %q is %s and cannot take a human judgment", requirementRef, r.Status)
		if r.Status == domain.RequirementRemoved {
			msg = fmt.Sprintf("requirement %q was removed by a PRD revision (codes are renumbered when the PRD changes)", requirementRef)
		}
		if live := e.liveRequirementCodes(ctx, initiativeID); live != "" {
			msg += "; current requirements: " + live
		}
		return errors.New(msg)
	}
	// store.RecordHumanEvidence, not a separate ClearVerificationEvidence +
	// N*CreateVerificationEvidence + MarkRequirementFailed/Waived (review
	// MEDIUM: RecordHumanEvidence atomicity): that used to be N+2 separate
	// transactions, and a crash between any two of them destroyed the prior
	// judgment without recording the new one -- an empty evidence set left
	// standing under whatever status (e.g. `verified`) the requirement had
	// before the call. One transaction: either the clear, every criterion's
	// new evidence, and the status transition all land, or none of them do.
	return e.db.RecordHumanEvidence(ctx, initiativeID, r.ID, len(r.AcceptanceCriteria), status, note, actor)
}

// RecordHumanPass records a human "pass" evidence for every acceptance criterion
// of a requirement (§70, review B10).
func (e *Engine) RecordHumanPass(ctx context.Context, initiativeID, requirementRef, note, actor string) error {
	return e.RecordHumanEvidence(ctx, initiativeID, requirementRef, domain.VerificationPass, note, actor)
}

// VerifyInitiative computes coverage across all approved requirements, marks a
// requirement verified when every mandatory criterion has a pass evidence, and
// completes the initiative when every requirement is verified and there are no
// open blocking findings (§70, review B4). It is idempotent and deterministic.
//
// review H7: takes mu, the same mutex Execute/ApplyChangeSet/RevertChangeSet
// hold for their whole duration, so this cannot run concurrently with any of
// them actually mutating files or the task/change-set graph. Before this,
// verify ran with no synchronization of its own; store.CompleteInitiative's
// CAS only excludes `failed`, not `running` (deliberately -- the documented
// apply-then-verify sequence verifies while the row still reads `running`
// after apply's own operation goroutine has not yet released its claim, and
// that must keep working), so nothing stopped this from reaching
// CompleteInitiative WHILE one of those three was still actively writing.
// Proven: an apply mid-file-write let a concurrent verify complete the
// initiative, after which a third request (revise) claimed `running` FROM
// the `complete` verify had just manufactured and started superseding
// requirements while apply's files were still landing -- two pipelines on
// one initiative. Taking mu here makes verify wait for the real work to
// finish (mu already excludes the other three from each other and from
// itself); it does not need to wait for `running` to clear back to a resting
// status, which is a separate, much narrower race ReleaseInitiativeClaim's
// own CAS closes.
func (e *Engine) VerifyInitiative(ctx context.Context, initiativeID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	reqs, err := e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return err
	}

	for _, r := range reqs {
		// A fully-covered requirement in an approvable state (approved, or a
		// prior fail/waive that a human has now re-passed) is marked verified.
		switch r.Status {
		case domain.RequirementApproved, domain.RequirementFailed, domain.RequirementWaived:
		default:
			continue // draft, removed, or already verified
		}
		covered, err := e.requirementCovered(ctx, r)
		if err != nil {
			return err
		}
		if !covered {
			continue
		}
		if err := e.db.MarkRequirementVerified(ctx, r.ID, store.ActorOrchestrator); err != nil {
			return err
		}
	}

	// Every active requirement must now be verified before the initiative can
	// reach a terminal "complete" state.
	reqs, err = e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return err
	}
	// Zero requirements is not "everything verified". The loop below concludes
	// allVerified vacuously when there is nothing to walk, and the write that
	// followed set `complete` over anything -- including a `failed` initiative
	// that died at framing before a single requirement existed (DX audit 7 P0-2).
	//
	// The predicate is "at least one requirement that is not removed", and each
	// half of that matters. len(reqs) alone does not close it: Engine.Revise
	// supersedes every requirement before regenerating, so a model failure there
	// leaves N removed requirements and zero active ones, and the loop `continue`s
	// all N. Excluding waived would go too far the other way and kill the
	// documented all-waived flow, which audit 5's A2 proposed and a plan review
	// rejected for exactly that reason -- waived is a human's judgment that the
	// requirement is out of scope, not an absence of work.
	inScope := 0
	for _, r := range reqs {
		if r.Status != domain.RequirementRemoved {
			inScope++
		}
	}
	if inScope == 0 {
		return nil // nothing was ever built; not done, and not an error
	}

	allVerified := true
	for _, r := range reqs {
		// Removed/superseded requirements are not part of the active set and can
		// never reach "verified"; skip them (review H1) so a revise cycle does not
		// permanently wedge the completion gate. Waived requirements are out of
		// scope, so they are excluded from the gate the same way.
		if r.Status == domain.RequirementRemoved || r.Status == domain.RequirementWaived {
			continue
		}
		if r.Status != domain.RequirementVerified {
			allVerified = false
			break
		}
	}
	// The quality half of the gate (verify.dimensions): every GATED
	// dimension's latest result, measured against the initiative's current
	// applied work and policy, must be pass, warn or not_applicable. Advisory
	// dimensions never reach this; a gated one that failed, was not measured,
	// or is stale holds completion exactly as an unverified requirement does.
	// MeasureQuality is what records results; this only reads them, so the
	// gate stays fast and deterministic.
	if allVerified {
		sc, err := e.QualityScorecard(ctx, initiativeID)
		if err != nil {
			return err
		}
		if len(sc.GateUnmet) > 0 {
			allVerified = false
		}
	}
	if !allVerified {
		// A human can fail a previously-verified requirement after completion
		// (re-evaluation). That must not leave the initiative in a false
		// "complete" state, so downgrade it back to needing human judgment.
		ini, err := e.db.GetInitiative(ctx, initiativeID)
		if err != nil {
			return err
		}
		if ini.Status == domain.InitiativeComplete {
			// The plan is not the problem here and must not be offered as the
			// fix: revise-plan refuses outright once change sets exist, and
			// approve-plan burns an adversarial review to arrive back at the
			// same missing evidence. What this needs is `idea verify`.
			return e.db.NeedsHumanJudgment(ctx, initiativeID, domain.JudgmentVerification, store.ActorOrchestrator)
		}
		return nil // not done yet; no error
	}

	// Nothing built is not done. A person's pass on every requirement right
	// after the PRD (no plan, no change set) completed the initiative, and the
	// run report then showed criteria passed for files that never existed (UX
	// pass 2026-12). Completion needs at least one applied change set that
	// changed something, unless every in-scope requirement was waived (the
	// documented all-waived flow: a person ruled the work out of scope).
	built, err := e.anythingBuilt(ctx, initiativeID)
	if err != nil {
		return err
	}
	if !built && !allWaived(reqs) {
		return nil // verified, but nothing has been built yet; not done
	}

	blocking, err := e.hasOpenBlockingFindings(ctx, initiativeID)
	if err != nil {
		return err
	}
	if blocking {
		return fmt.Errorf("workflow: initiative has open blocking findings; cannot complete")
	}
	// CompleteInitiative, not SetInitiativeStatus: the write refuses to run over
	// a `failed` initiative. See its doc comment.
	return e.db.CompleteInitiative(ctx, initiativeID, store.ActorOrchestrator)
}

// requirementCovered reports whether every mandatory acceptance criterion of r
// has at least one pass evidence.
func (e *Engine) requirementCovered(ctx context.Context, r domain.Requirement) (bool, error) {
	total := len(r.AcceptanceCriteria)
	if total == 0 {
		return false, nil
	}
	passed, err := e.db.PassedCriterionKeys(ctx, r.ID)
	if err != nil {
		return false, err
	}
	var manual map[string]bool
	if e.snapshotConfig().cfg.Autopilot.Enabled {
		if manual, err = e.awaitingPersonCriteria(ctx, r); err != nil {
			return false, err
		}
	}
	count := 0
	for i := range r.AcceptanceCriteria {
		key := domain.CriterionKey(r.ID, i)
		if passed[key] || manual[key] {
			count++
		}
	}
	return count == total, nil
}

// awaitingPersonCriteria are the criteria of r that a command cannot decide and
// that nothing has failed: their newest evidence is needs_manual. Under
// autopilot they do not hold the requirement, and so the release, back: the
// run ends with no human action, and the criteria stay needs_manual, which is
// what Coverage and the run report list as "needs you". A criterion whose
// evidence says fail, and one with no evidence at all (its task was never
// applied), is not here, and does hold it.
func (e *Engine) awaitingPersonCriteria(ctx context.Context, r domain.Requirement) (map[string]bool, error) {
	evs, err := e.db.ListEvidenceByRequirement(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	latest := map[string]domain.VerificationStatus{}
	for _, ev := range evs { // oldest first, so the last write is the newest
		latest[ev.CriterionKey] = ev.Status
	}
	out := map[string]bool{}
	for k, st := range latest {
		if st == domain.VerificationNeedsManual {
			out[k] = true
		}
	}
	return out, nil
}

// hasOpenBlockingFindings reports whether the initiative has any undisposed
// critical/high finding.
//
// C1: a finding saved with Advisory=true is never blocking here, regardless
// of severity or disposition. Advisory is how quick rigor (and the
// deterministic PRD/plan paths that accept a quick-calibrated review)
// records "the reviewer raised this, but it did not gate approval" -- if
// this check still counted it, approval would succeed and then `idea
// verify`/complete would refuse forever with no way to un-stick the
// initiative (see review C1).
func (e *Engine) hasOpenBlockingFindings(ctx context.Context, initiativeID string) (bool, error) {
	findings, err := e.db.ListFindingsByInitiative(ctx, initiativeID)
	if err != nil {
		return false, err
	}
	for _, f := range findings {
		if f.Advisory {
			continue
		}
		if f.Disposition == "" && f.Severity.Blocking() {
			return true, nil
		}
	}
	return false, nil
}

// anythingBuilt reports whether the build ran at all: an applied change set
// (a no-op one included) or a task marked done.
func (e *Engine) anythingBuilt(ctx context.Context, initiativeID string) (bool, error) {
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return false, err
	}
	// Applied, no-op included: a task the agent found already satisfied is
	// closed with an applied no-op, and that initiative must still complete
	// (red-team review). What is refused is no build at all.
	for _, cs := range sets {
		if cs.Status == domain.ChangeSetApplied {
			return true, nil
		}
	}
	tasks, err := e.db.ListTasks(ctx, initiativeID)
	if err != nil {
		return false, err
	}
	for _, t := range tasks {
		if t.Status == domain.TaskDone {
			return true, nil
		}
	}
	return false, nil
}

// allWaived reports whether every requirement still in the active set was
// waived by a person.
func allWaived(reqs []domain.Requirement) bool {
	n := 0
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved {
			continue
		}
		if r.Status != domain.RequirementWaived {
			return false
		}
		n++
	}
	return n > 0
}

// SetConfigBroken records that the project's harness.yaml no longer loads (msg
// is the load error), or that it loads again (""). The autopilot driver stops
// at its next step while it is set, instead of carrying on with a config the
// user has since changed (UX pass 2026-12).
func (e *Engine) SetConfigBroken(msg string) { e.cfgBroken.Store(msg) }

// ConfigBroken is the load error SetConfigBroken recorded, or "".
func (e *Engine) ConfigBroken() string {
	if v, ok := e.cfgBroken.Load().(string); ok {
		return v
	}
	return ""
}
