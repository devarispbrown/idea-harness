package workflow

import (
	"context"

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
	if e.snapshotConfig().cfg.Autopilot.PRDGate {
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
		open = open || q.Status == domain.QuestionOpen
	}
	if !open {
		return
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
			if perr != nil && e.log != nil {
				e.log.Warn("autopilot: could not record an answer", "initiative", initiativeID, "question", a.QuestionID, "err", perr)
			}
		}
	})
	if err != nil && e.log != nil {
		e.log.Warn("autopilot: could not answer the PRD's open questions; they wait in the inbox", "initiative", initiativeID, "err", err)
	}
}
