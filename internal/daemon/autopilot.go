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
	// Exactly one driver per initiative: the slot is taken here, atomically, and
	// given back when the driver's goroutine ends.
	r.driversMu.Lock()
	if r.drivers == nil {
		r.drivers = map[string]bool{}
	}
	if r.drivers[initiativeID] {
		r.driversMu.Unlock()
		return ""
	}
	r.drivers[initiativeID] = true
	r.driversMu.Unlock()
	release := func() {
		r.driversMu.Lock()
		delete(r.drivers, initiativeID)
		r.driversMu.Unlock()
	}
	opID, err := pr.db.CreateOperation(ctx, projectID, initiativeID, autopilotOperation)
	if err != nil {
		release()
		r.log.Error("autopilot: could not start the driver", "initiative", initiativeID, "err", err)
		return ""
	}
	r.launchOperation(opID, func(bg context.Context) {
		defer release()
		// The no-progress watchdog lives as long as the driver does.
		wctx, stopWatch := context.WithCancel(bg)
		defer stopWatch()
		go r.watchProgress(wctx, pr, initiativeID)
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

// driveAfterOperation is called when any operation ends. If it was on an
// initiative that autopilot drives, and the initiative is at rest ready for work
// (a human's execute, apply, retry or approve just finished), a driver is
// started unless one is already running.
func (r *Runtime) driveAfterOperation(opID string) {
	if r.isClosing() {
		return
	}
	ctx := context.Background()
	pr, op, err := r.findOperation(ctx, opID)
	if err != nil || op.InitiativeID == "" || op.Type == autopilotOperation || !pr.engine.AutopilotEnabled() {
		return
	}
	ini, err := pr.db.GetInitiative(ctx, op.InitiativeID)
	if err != nil || (ini.Status != domain.InitiativeApproved && ini.Status != domain.InitiativePlanApproved) {
		return
	}
	r.startAutopilot(pr, op.ProjectID, op.InitiativeID)
}

// resumeCapParked restarts the runs that were parked at a cap the config or
// budget no longer reaches (after a reload, or a budget change).
func (r *Runtime) resumeCapParked(pr *projectRuntime, projectID string) {
	if !pr.engine.AutopilotEnabled() {
		// Budget parks are not autopilot's, and have their own resume path.
		return
	}
	ids, err := pr.engine.ResumeCapParked(context.Background())
	if err != nil {
		r.log.Warn("autopilot: could not check parked runs against the caps", "project", projectID, "err", err)
		return
	}
	for _, id := range ids {
		r.log.Info("autopilot: a cap was raised; resuming the run", "initiative", id)
		r.startAutopilot(pr, projectID, id)
	}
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
