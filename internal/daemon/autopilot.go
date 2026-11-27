package daemon

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// The autopilot driver, daemon half (milestone 10, S3).
//
// engine.DriveAutopilot is the loop; this file starts it. With autopilot on,
// `idea new` is enough: once the PRD is reviewed and approved the daemon
// launches one "autopilot_drive" operation for the initiative, and that
// operation runs it to done, failed, or parked. Nothing else is asked of the
// user.
//
// The operation does not claim the initiative for its whole length (the
// engine claims it for each step and leaves it at rest in between), so it is
// not in claimingOperationTypes: a panic in it must not steal another
// operation's claim.

const autopilotOperation = "autopilot_drive"

// startAutopilot launches the driver for an initiative when autopilot is on.
// It returns the operation id, or "" when it did not start one (autopilot is
// off, or this initiative already has a driver running).
func (r *Runtime) startAutopilot(pr *projectRuntime, projectID, initiativeID string) string {
	if !pr.engine.AutopilotEnabled() {
		return ""
	}
	ctx := context.Background()
	ops, err := pr.db.ListOperationsByInitiative(ctx, initiativeID)
	if err == nil {
		for _, op := range ops {
			if op.Type == autopilotOperation && (op.Status == domain.OperationRunning || op.Status == domain.OperationPending) {
				return ""
			}
		}
	}
	opID, err := pr.db.CreateOperation(ctx, projectID, initiativeID, autopilotOperation)
	if err != nil {
		r.log.Error("autopilot: could not start the driver", "initiative", initiativeID, "err", err)
		return ""
	}
	r.launchOperation(opID, func(bg context.Context) {
		res, runErr := pr.engine.DriveAutopilot(bg, initiativeID)
		sctx := context.WithoutCancel(bg)
		switch {
		case runErr != nil && bg.Err() != nil && r.isClosing():
			// The daemon is stopping, not the run: leave the operation unfinished so the
			// next start finds it (reconcileStaleOperations) and carries on.
			r.log.Info("autopilot: paused for a daemon restart", "initiative", initiativeID)
			return
		case runErr != nil:
			r.failOperation(opID, initiativeID, "autopilot run failed", bg, pr, runErr, !errors.Is(runErr, workflow.ErrBudgetExceeded))
			return
		}
		if err := pr.db.SetOperationStatus(sctx, opID, domain.OperationSucceeded, string(res.Outcome)); err != nil {
			r.log.Error("autopilot: could not record the run's outcome", "initiative", initiativeID, "err", err)
		}
		r.log.Info("autopilot run ended", "initiative", initiativeID, "outcome", res.Outcome, "reason", res.Reason, "why", res.Why)
	})
	return opID
}

func (r *Runtime) isClosing() bool {
	r.cancelMu.Lock()
	defer r.cancelMu.Unlock()
	return r.closing
}

// resumeInterruptedAutopilot is reconcileStaleOperations' answer to an
// autopilot_drive operation that was running when the daemon stopped: the run
// is journaled as paused, the initiative is put back where it was resting, and
// a new driver continues. It reports whether it handled the operation; false
// means the caller fails the initiative as it would for any operation.
func (r *Runtime) resumeInterruptedAutopilot(ctx context.Context, pr *projectRuntime, op domain.Operation) bool {
	if op.Type != autopilotOperation || op.InitiativeID == "" || !pr.engine.AutopilotEnabled() {
		return false
	}
	ini, err := pr.db.GetInitiative(ctx, op.InitiativeID)
	if err != nil {
		return false
	}
	sctx := context.WithoutCancel(ctx)
	if ini.Status == domain.InitiativeRunning {
		prev, err := pr.db.PreviousInitiativeStatus(sctx, ini.ID, math.MaxInt64, true)
		if err != nil || !r.restoreStatus(sctx, pr, ini.ID, prev) {
			return false
		}
	}
	pr.engine.MarkAutopilotPaused(sctx, ini.ID, "the daemon restarted; the run continues")
	r.log.Warn("autopilot: a run was interrupted by a daemon restart; resuming it", "initiative", ini.ID)
	r.startAutopilot(pr, op.ProjectID, ini.ID)
	return true
}

// restoreStatus puts an initiative back to a resting status named as the event
// log records it ("plan_approved", "needs_human_judgment:plan_review").
func (r *Runtime) restoreStatus(ctx context.Context, pr *projectRuntime, initiativeID, recorded string) bool {
	status, reason, _ := strings.Cut(recorded, ":")
	switch domain.InitiativeStatus(status) {
	case domain.InitiativeApproved, domain.InitiativePlanApproved:
		return pr.db.ReleaseInitiativeClaim(ctx, initiativeID, domain.InitiativeStatus(status), store.ActorOrchestrator) == nil
	case domain.InitiativeNeedsHumanJudgment:
		return pr.db.NeedsHumanJudgment(ctx, initiativeID, domain.JudgmentReason(reason), store.ActorOrchestrator) == nil
	}
	return false
}
