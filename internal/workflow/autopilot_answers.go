package workflow

import (
	"context"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// apAnswerQuestions is autopilot taking the PRD gate's last human chore: the
// open questions the intake raised. With no prd_gate it asks the product
// manager for an answer to each (SuggestAnswers, the call the UI's "suggest
// answers" button makes) and records them as autopilot, the way a person's
// answer is recorded as a person. A question that is flagged as needing
// clarification is answered too: the PRD already passed its review and was
// approved without it, and a run that waits for a person it was told not to
// need is the thing autopilot exists to avoid. A failure leaves the questions
// open, in the inbox; it never stops the run.
func (e *Engine) apAnswerQuestions(ctx context.Context, initiativeID string) {
	e.apAnswerQuestionsOnce(ctx, initiativeID, nil)
}

// apAnswerQuestionsOnce is apAnswerQuestions for a driver that calls it after
// every step: tried holds the questions already attempted in this drive, so a
// model call that failed is not repeated for the same questions on each step.
// It is a no-op, with no model call, when no question is open.
func (e *Engine) apAnswerQuestionsOnce(ctx context.Context, initiativeID string, tried map[string]bool) {
	if ini, err := e.db.GetInitiative(ctx, initiativeID); err != nil || e.apQuestionsHeld(ini) {
		return
	}
	blobs := e.snapshotConfig().blobs
	if blobs == nil {
		return
	}
	qs, err := e.db.ListQuestions(ctx, initiativeID)
	if err != nil {
		return
	}
	open := false
	for _, q := range qs {
		if q.Status == domain.QuestionOpen && !tried[q.ID] {
			open = true
		}
	}
	if !open {
		return
	}
	for _, q := range qs {
		if q.Status == domain.QuestionOpen && tried != nil {
			tried[q.ID] = true
		}
	}
	err = e.SuggestAnswers(ctx, initiativeID, func(answers []domain.SuggestedAnswer) {
		for _, a := range answers {
			if a.Answer == "" {
				continue
			}
			digest, perr := blobs.Put([]byte(e.redact(a.Answer)))
			if perr == nil {
				perr = e.db.AnswerQuestion(ctx, a.QuestionID, digest, store.ActorAutopilot)
			}
			if perr != nil {
				if e.log != nil {
					e.log.Warn("autopilot: could not record an answer", "initiative", initiativeID, "question", a.QuestionID, "err", perr)
				}
				continue
			}
			e.apAppend(ctx, initiativeID, apEvDecided, apRecord{
				Kind: "question", Item: oneLine(a.Question, 160), Chosen: oneLine(e.redact(a.Answer), 200),
			})
		}
	})
	if err != nil && e.log != nil {
		e.log.Warn("autopilot: could not answer the PRD's open questions; they wait in the inbox", "initiative", initiativeID, "err", err)
	}
}

// apDecisionsHeld reports whether a gate keeps the initiative's open decisions
// for a person: prd_gate while the PRD is not approved, plan_gate while the plan
// is not. After both the run is executing and nobody is waiting to look.
func (e *Engine) apDecisionsHeld(ini domain.Initiative) bool {
	ap := e.snapshotConfig().cfg.Autopilot
	return (ap.PRDGate && apPRDPhase(ini)) || (ap.PlanGate && apPlanPhase(ini))
}

// apQuestionsHeld is the same rule for the PRD's open questions: with
// prd_gate they are a person's until the PRD is approved, then autopilot's.
func (e *Engine) apQuestionsHeld(ini domain.Initiative) bool {
	return e.snapshotConfig().cfg.Autopilot.PRDGate && apPRDPhase(ini)
}

// A gate fails closed: while the initiative waits on a person (needs_human_
// judgment) for a reason that is empty, unknown, or not one of those listed
// below as belonging to another phase, the gate holds. The lists name what is
// OUTSIDE each phase, never what is inside it, so a reason added later (or
// budget_exceeded, which can park any phase) keeps a person's gate shut.
var (
	// apOutsidePRD: parks that only happen once the PRD is approved.
	apOutsidePRD = map[domain.JudgmentReason]bool{
		domain.JudgmentPlanDependencies: true, domain.JudgmentPlanReview: true, domain.JudgmentVerification: true,
		domain.JudgmentFixRoundsExhausted: true, domain.JudgmentCapHit: true, domain.JudgmentHardStop: true,
		domain.JudgmentPlanGate: true,
	}
	// apOutsidePlan: parks of the PRD phase and of execution.
	apOutsidePlan = map[domain.JudgmentReason]bool{
		domain.JudgmentPRDReview: true, domain.JudgmentPRDGate: true, domain.JudgmentVerification: true,
		domain.JudgmentFixRoundsExhausted: true, domain.JudgmentCapHit: true, domain.JudgmentHardStop: true,
	}
)

func apPRDPhase(ini domain.Initiative) bool {
	return ini.Status == domain.InitiativeDraft ||
		(ini.Status == domain.InitiativeNeedsHumanJudgment && !apOutsidePRD[ini.JudgmentReason])
}

// apPlanPhase is the planning phase: the PRD is approved, the plan is not. A
// plan that parked on its dependencies is still the plan awaiting a person.
func apPlanPhase(ini domain.Initiative) bool {
	return ini.Status == domain.InitiativeApproved ||
		(ini.Status == domain.InitiativeNeedsHumanJudgment && !apOutsidePlan[ini.JudgmentReason])
}

// apResolveDecisions is autopilot taking the decisions the model raised and
// recommended an answer to: each open decision whose recommendation names
// exactly one of its options is resolved as autopilot, through the same store
// call a person's answer uses, and journaled so the run report lists it. A
// decision with no options, no recommendation, or a recommendation that matches
// no option (or several) stays open in the inbox; nothing here is an error, and
// the run goes on. With the gate for the current phase on, a person decides.
func (e *Engine) apResolveDecisions(ctx context.Context, initiativeID string) {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil || e.apDecisionsHeld(ini) {
		return
	}
	decs, err := e.db.ListDecisions(ctx, initiativeID)
	if err != nil {
		return
	}
	// A decision a person reopened is theirs: ReopenDecision keeps the
	// recommendation, so without this the next step would answer it again.
	// Who reopened it is the actor of its decision.reopened event.
	var taken map[string]bool
	for _, d := range decs {
		if d.Status != domain.DecisionOpen || len(d.Options) == 0 || strings.TrimSpace(d.Recommendation) == "" {
			continue
		}
		if taken == nil {
			if taken, err = e.db.DecisionsReopenedBy(ctx, initiativeID, store.ActorAutopilot); err != nil {
				return // cannot tell whose it is; leave them all
			}
		}
		if taken[d.ID] {
			continue
		}
		chosen, ok, _ := MatchRecommendationOption(d.Options, d.Recommendation)
		if !ok {
			continue
		}
		if err := e.db.ResolveDecision(ctx, d.ID, chosen, store.ActorAutopilot); err != nil {
			// Resolved by a person meanwhile, or a store failure: either way the
			// decision is not autopilot's to record.
			if e.log != nil {
				e.log.Warn("autopilot: could not resolve a decision", "initiative", initiativeID, "decision", d.Code, "err", err)
			}
			continue
		}
		e.apAppend(ctx, initiativeID, apEvDecided, apRecord{
			Kind: "decision", Item: d.Code, Why: oneLine(d.Question, 160), Chosen: oneLine(chosen, 200),
		})
		e.apAckRequirementOnlyStale(ctx, initiativeID, d.ID)
	}
}

// apAckRequirementOnlyStale acknowledges, as autopilot, the stale marks its own
// answer to a decision left when they name requirements only. Resolving a
// decision the requirements cite marks them stale so a person rereads their
// wording against the answer; under autopilot nobody does, and with no task or
// change set marked nothing was built without the answer -- the plan written
// next reads it. Real run 16: autopilot settled DEC-1 before the plan, and the
// merged run showed "1 item may be invalid since DEC-1 changed" on every page
// with an empty inbox. A mark on a task or change set (the decision was
// answered after work was built on it) is left for a person. The marks stay in
// the timeline, cleared by autopilot.
func (e *Engine) apAckRequirementOnlyStale(ctx context.Context, initiativeID, decisionID string) {
	items, err := e.db.ListStaleItems(ctx, initiativeID)
	if err != nil {
		return
	}
	var mine []domain.StaleItem
	for _, it := range items {
		if it.DecisionID != decisionID {
			continue
		}
		if it.TargetType != "requirement" {
			return
		}
		mine = append(mine, it)
	}
	for _, it := range mine {
		if err := e.db.ClearStaleItem(ctx, initiativeID, it.ID, store.ActorAutopilot); err != nil && e.log != nil {
			e.log.Warn("autopilot: could not acknowledge a stale requirement", "initiative", initiativeID, "stale", it.ID, "err", err)
		}
	}
}

// AckStaleAtGate acknowledges, as the person who approved, the stale marks
// their own answers left while a PRD or plan waited at autopilot's prd_gate or
// plan_gate. The gate keeps the open decisions for that person, so they answer
// them while it waits -- and answering marks the requirements (and, at
// plan_gate, the tasks) that cite the decision stale. Nothing was built yet
// (approve-plan refuses once a change set exists), the "may be invalid" banner
// is on the page they approve from, and the approval item counts the marks;
// under autopilot nobody acknowledges them later. Real run 18: DEC-1 and DEC-2
// answered at plan_gate left "5 items may be invalid since DEC-1 and DEC-2
// changed" on the merged run, with an empty inbox.
//
// Only those marks: created since the gate stop (ini.UpdatedAt, the park's
// status write), by a decision a person decided. A mark from before the gate,
// or from a decision reopened and left open, stays for a person, as
// ClearStaleItemsForInitiative leaves requirement marks. The marks stay in the
// timeline, cleared by the person.
func (e *Engine) AckStaleAtGate(ctx context.Context, ini domain.Initiative) {
	items, err := e.gateStaleItems(ctx, ini)
	if err != nil {
		if e.log != nil {
			e.log.Warn("could not list stale marks at the gate", "initiative", ini.ID, "err", err)
		}
		return
	}
	for _, it := range items {
		if err := e.db.ClearStaleItem(ctx, ini.ID, it.ID, store.HumanActor); err != nil && e.log != nil {
			e.log.Warn("could not acknowledge a stale mark at the gate", "initiative", ini.ID, "stale", it.ID, "err", err)
		}
	}
}

// gateStaleItems is what AckStaleAtGate clears, and what the approval item
// counts: active marks created since the gate stop by a decision a person
// decided.
func (e *Engine) gateStaleItems(ctx context.Context, ini domain.Initiative) ([]domain.StaleItem, error) {
	items, err := e.db.ListStaleItems(ctx, ini.ID)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	decs, err := e.db.ListDecisions(ctx, ini.ID)
	if err != nil {
		return nil, err
	}
	byPerson := map[string]bool{}
	for _, d := range decs {
		if d.Status == domain.DecisionDecided && d.ResolvedBy == store.HumanActor {
			byPerson[d.ID] = true
		}
	}
	var out []domain.StaleItem
	for _, it := range items {
		if byPerson[it.DecisionID] && !it.CreatedAt.Before(ini.UpdatedAt) {
			out = append(out, it)
		}
	}
	return out, nil
}
