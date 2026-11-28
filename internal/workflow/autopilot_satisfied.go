package workflow

import (
	"context"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// A satisfied task (autopilot only).
//
// A task can come back as a NoOp change set because the work it names was
// already done by an earlier task (a planner that adds a "verify the earlier
// work" task, or two tasks that implement one requirement). Without autopilot
// that leaves the task proposed for a person (execute.go, C4). Under autopilot
// a NoOp used to be a "finding:no_op" signal, so two NoOp rounds parked the task
// and the release never merged even though every criterion passed.
//
// apSatisfiedNoOp recognises the harmless case, and apMarkSatisfied closes it.
// The only persisted state is the journal event autopilot.satisfied: the task
// itself is set done, and taskDependenciesApplied (which otherwise insists on
// an applied, non-NoOp change set) also accepts a done task the journal says
// was satisfied. No schema change and no new column; the change set stays a
// NoOp, so ImplementsTask() is unchanged for every other reader.

// apSatisfiedNoOp reports whether a change set that changed nothing means the
// task is already done: it is a NoOp with a completed review, the assessment
// found nothing wrong with it except that it changed nothing (no blocking
// finding, no failing check or criterion), and every requirement the task
// implements is satisfied. A requirement is satisfied when it is verified, or
// when it has at least one machine criterion and every machine criterion has
// pass evidence or a passing, trusted verify result on this change set. Manual
// criteria are not counted either way, as in the verify gate.
func (e *Engine) apSatisfiedNoOp(ctx context.Context, cs *domain.ChangeSet, a apAssessment) (bool, string, error) {
	if !cs.NoOp || a.Park != "" || len(a.Blocking) > 0 || !cs.ReviewCompleted() {
		return false, "", nil
	}
	if len(a.Signals) != 1 || a.Signals[0] != "finding:no_op" {
		return false, "", nil
	}
	if cs.Status != domain.ChangeSetReviewRequired && cs.Status != domain.ChangeSetApproved {
		return false, "", nil
	}
	reqs, err := e.implementedRequirements(ctx, cs)
	if err != nil || len(reqs) == 0 {
		return false, "", err
	}
	results, _, err := e.verifyResultsFor(ctx, cs.ID)
	if err != nil {
		return false, "", err
	}
	var codes []string
	for _, r := range reqs {
		if r.Status == domain.RequirementWaived {
			continue
		}
		if r.Status == domain.RequirementVerified {
			codes = append(codes, r.Code)
			continue
		}
		evs, err := e.db.ListEvidenceByRequirement(ctx, r.ID)
		if err != nil {
			return false, "", err
		}
		latest := map[string]domain.VerificationEvidence{}
		for _, ev := range evs { // oldest first: the last write is the newest
			latest[ev.CriterionKey] = ev
		}
		machine := 0
		for i, ac := range r.AcceptanceCriteria {
			if !ac.MachineCheckable() || ac.DeclaredManual() {
				continue
			}
			machine++
			key := domain.CriterionKey(r.ID, i)
			if res, ok := results[key]; ok && res.Ran && res.Passed && res.Trusted {
				continue
			}
			if ev, ok := latest[key]; ok && ev.Status == domain.VerificationPass {
				continue
			}
			return false, "", nil
		}
		if machine == 0 {
			return false, "", nil
		}
		codes = append(codes, r.Code)
	}
	if len(codes) == 0 {
		return false, "", nil
	}
	return true, "nothing to change: " + strings.Join(codes, ", ") + " already satisfied (every machine criterion passes)", nil
}

// apMarkSatisfied closes a task whose change set was a satisfied NoOp: the
// change set is closed as rejected (it touched nothing and must not stay open),
// the task becomes done, and autopilot.satisfied is journaled.
func (e *Engine) apMarkSatisfied(ctx context.Context, initiativeID string, task domain.Task, cs *domain.ChangeSet, why string) error {
	ctx = context.WithoutCancel(ctx)
	if cs.Status == domain.ChangeSetReviewRequired || cs.Status == domain.ChangeSetApproved {
		if err := e.db.TransitionChangeSet(ctx, cs.ID, cs.Status, domain.ChangeSetRejected, store.ActorAutopilot); err != nil {
			return err
		}
	}
	if err := e.db.SetTaskStatus(ctx, task.ID, domain.TaskDone); err != nil {
		return err
	}
	st, _ := e.apState(ctx, initiativeID)
	round := 0
	if t := st.Tasks[task.ID]; t != nil {
		round = t.Rounds
	}
	rec := apRecord{Task: task.Code, TaskID: task.ID, ChangeSet: cs.HumanID, Round: round, Why: why}
	e.apAppend(ctx, initiativeID, apEvSatisfied, rec)
	rec.Outcome = apOutcomeSatisfied
	e.apAppend(ctx, initiativeID, apEvResult, rec)
	return nil
}

// apTaskSatisfied reports whether autopilot closed the task as satisfied and it
// is still done. It reads the journal, and only on the path where a dependency
// has no applied change set.
func (e *Engine) apTaskSatisfied(ctx context.Context, initiativeID, taskID string) (bool, error) {
	t, err := e.db.GetTask(ctx, taskID)
	if err != nil || t.Status != domain.TaskDone {
		return false, err
	}
	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return false, err
	}
	ts := st.Tasks[taskID]
	return ts != nil && ts.Satisfied, nil
}
