package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// The autopilot driver and its fix loop (milestone 10, S3, §4.3).
//
// DriveAutopilot is `idea run --until-human` running inside the engine: it
// asks NextAction what the initiative needs and does it, until the initiative
// is done, failed, parked, or in someone else's hands. NextAction is the one
// place that knows the order of the steps; under autopilot it answers with the
// steps a human used to take (gate a change set, apply it) as steps the driver
// takes itself.
//
// Everything is serial. S7 (parallel tasks) is the slice that changes that.
//
// What a run did is kept in the initiative's event journal, as events of type
// "autopilot.*" whose operation is a JSON record (apRecord), so there is no new
// table: rounds per task, what parked a task, every replan and pause. The
// report (AutopilotReport) and the no-progress rule are both folds of it, so
// they survive a daemon restart.

const (
	apEvStarted = "autopilot.started"
	apEvRound   = "autopilot.round"  // a round of a task began
	apEvResult  = "autopilot.result" // what the round ended as
	// apEvWarning is synthetic: apJournal makes it from a release-worktree
	// setup note that carries warnings (Rec.Why holds them). Never written.
	apEvWarning = "autopilot.warning"
	apEvPark    = "autopilot.park"
	apEvUnpark  = "autopilot.unpark"
	apEvReplan  = "autopilot.replan"
	apEvPaused  = "autopilot.paused"
	apEvResumed = "autopilot.resumed"
	apEvDone    = "autopilot.finished"
	apEvDecided = "autopilot.decided" // an open question or decision autopilot answered
	// apEvSatisfied: a task whose change set was a NoOp, with every requirement
	// it implements already satisfied, was marked done with nothing to change.
	// It is also what lets the task's dependents run (taskDependenciesApplied).
	apEvSatisfied = "autopilot.satisfied"

	// Events the run emits for what reads them (the notification bus, the web
	// UI's event stream) rather than for its own bookkeeping. The first four
	// are notifications (§4.7; apEvPaused is the fifth); the rest say how the
	// run and its release ended.
	apEvReady      = "autopilot.ready_for_review"
	apEvEscalated  = "autopilot.escalated"
	apEvCapHit     = "autopilot.cap_hit"
	apEvNoProgress = "autopilot.no_progress"
	apEvMerged     = "autopilot.merged"
	apEvMergeSkip  = "autopilot.merge_skipped"
	apEvComplete   = "autopilot.complete"

	apOutcomeApplied   = "applied"
	apOutcomeFix       = "fix"
	apOutcomeParked    = "parked"
	apOutcomeSatisfied = "satisfied"

	// apMaxSteps bounds one DriveAutopilot call. Every step either changes the
	// initiative or ends the call; this is the backstop for one that does not.
	apMaxSteps = 2000
	// apReplans is how many times the plan is regenerated for a defect before
	// the run parks.
	apReplans = 1
	// apReviewRetries is how many times an unavailable change-set review is
	// retried before the change set goes back to the agent.
	apReviewRetries = 1
)

// apReviewBackoff is the wait before a review retry (grows by attempt). A
// variable so a test does not sleep.
var apReviewBackoff = 3 * time.Second

// apBusyBackoff is how long the driver waits between looks at an initiative
// that another operation holds. A variable so a test does not wait.
var apBusyBackoff = 5 * time.Second

// apBusyLimit is the longest one DriveAutopilot call waits for others: the
// minutes the run's cap has left (at least one).
func (e *Engine) apBusyLimit(ctx context.Context, initiativeID string) time.Duration {
	left := time.Duration(e.snapshotConfig().cfg.Autopilot.ReleaseMinutes()) * time.Minute
	if used, err := e.apAgentMinutes(ctx, initiativeID); err == nil {
		left -= time.Duration(used * float64(time.Minute))
	}
	if left < time.Minute {
		left = time.Minute
	}
	return left
}

// apRecord is the JSON in an autopilot event's operation.
type apRecord struct {
	Task      string                `json:"task,omitempty"` // TASK-n
	TaskID    string                `json:"task_id,omitempty"`
	ChangeSet string                `json:"change_set,omitempty"` // CHG-n
	Round     int                   `json:"round,omitempty"`
	Outcome   string                `json:"outcome,omitempty"`
	Signals   []string              `json:"signals,omitempty"`
	Reason    domain.JudgmentReason `json:"reason,omitempty"`
	Why       string                `json:"why,omitempty"`
	// Summary and Inbox are on the notification events: the report in one
	// line, and how many items wait for a person.
	Summary string `json:"summary,omitempty"`
	Inbox   int    `json:"inbox,omitempty"`
	// Kind ("question" or "decision"), Item (the decision code or the question)
	// and Chosen (the answer) are on apEvDecided; Why is the decision's question.
	Kind   string `json:"kind,omitempty"`
	Item   string `json:"item,omitempty"`
	Chosen string `json:"chosen,omitempty"`
	// MergeSHA is on apEvMerged.
	MergeSHA string `json:"merge_sha,omitempty"`
}

type apEntry struct {
	Type string
	Seq  int64
	At   time.Time
	Rec  apRecord
}

func (e *Engine) apAppend(ctx context.Context, initiativeID, eventType string, rec apRecord) {
	e.apAppendAs(ctx, initiativeID, eventType, rec, store.ActorAutopilot)
}

// apAppendAs journals an autopilot event under an actor: a person who resumes a
// parked task is recorded as the person, not as autopilot.
func (e *Engine) apAppendAs(ctx context.Context, initiativeID, eventType string, rec apRecord, actor string) {
	b, err := json.Marshal(rec)
	if err == nil {
		err = e.db.ApplyNoop(context.WithoutCancel(ctx), store.Event{
			AggregateType: "initiative", AggregateID: initiativeID, Actor: actor,
			EventType: eventType, Operation: string(b),
		})
	}
	if err != nil && e.log != nil {
		e.log.Warn("could not record an autopilot event", "initiative", initiativeID, "type", eventType, "err", err)
	}
}

// apJournal reads every autopilot event of an initiative, oldest first.
func (e *Engine) apJournal(ctx context.Context, initiativeID string) ([]apEntry, error) {
	var out []apEntry
	since := int64(0)
	for {
		rows, err := e.db.ListEventsForInitiative(ctx, initiativeID, since, 500)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			since = r.Seq
			if r.EventType == autopilotEvent {
				// A release-worktree setup note; its warnings ride this read
				// so the report needs no second scan of the event log.
				if _, rest, ok := strings.Cut(r.Operation, "; warning: "); ok {
					out = append(out, apEntry{Type: apEvWarning, Seq: r.Seq, At: r.CreatedAt(), Rec: apRecord{Why: rest}})
				}
				continue
			}
			if !strings.HasPrefix(r.EventType, "autopilot.") {
				continue
			}
			var rec apRecord
			_ = json.Unmarshal([]byte(r.Operation), &rec) // a record that does not decode is still an event
			out = append(out, apEntry{Type: r.EventType, Seq: r.Seq, At: r.CreatedAt(), Rec: rec})
		}
		if len(rows) < 500 {
			return out, nil
		}
	}
}

type apTaskState struct {
	Code   string
	Rounds int
	// Open: the newest round began and has no result yet. OpenPause is how
	// many pauses (daemon restarts) the journal had seen when it began. A round
	// begun again while still open, with a pause in between, was cut off by a
	// restart and is not counted twice. Without a pause the earlier attempt
	// ended some other way (a timeout, a model error) and was a real round.
	Open      bool
	OpenPause int
	Parked bool
	// Satisfied: autopilot closed the task as satisfied with nothing to change.
	Satisfied  bool
	Last       []string // signals of the last round that failed; nil after a success
	ParkReason domain.JudgmentReason
	ParkWhy    string
	// Limit is the rounds the task may use before its next park, when an unpark
	// set one (apRecord.Round on an unpark); zero means max_rounds_per_task.
	Limit int
}

// roundLimit is how many rounds the task may use now: what a resume granted,
// or the configured cap.
func (t *apTaskState) roundLimit(max int) int {
	if t != nil && t.Limit > 0 {
		return t.Limit
	}
	return max
}

type apState struct {
	Tasks       map[string]*apTaskState // by task id
	TotalRounds int
	Replans     int
	Resumes     int
	Paused      bool
	// RunPark is the reason the whole run was parked (a cap), if it was and
	// nothing has resumed it.
	RunPark domain.JudgmentReason
}

func apFold(entries []apEntry) apState {
	st := apState{Tasks: map[string]*apTaskState{}}
	pauses := 0
	task := func(rec apRecord) *apTaskState {
		t := st.Tasks[rec.TaskID]
		if t == nil {
			t = &apTaskState{}
			st.Tasks[rec.TaskID] = t
		}
		if rec.Task != "" {
			t.Code = rec.Task
		}
		return t
	}
	for _, en := range entries {
		switch en.Type {
		case apEvRound:
			t := task(en.Rec)
			if t.Open && pauses > t.OpenPause {
				// The earlier attempt never got a result and the daemon
				// restarted in between: it was cut off, not spent, so it must
				// not use up one of the task's rounds.
				t.Rounds--
				st.TotalRounds--
			}
			t.Open, t.OpenPause = true, pauses
			t.Rounds++
			st.TotalRounds++
		case apEvResult:
			t := task(en.Rec)
			t.Open = false
			if en.Rec.Outcome == apOutcomeApplied {
				t.Last = nil
			} else {
				t.Last = en.Rec.Signals
			}
		case apEvSatisfied:
			if en.Rec.TaskID != "" {
				t := task(en.Rec)
				t.Open = false
				t.Satisfied, t.Last = true, nil
			}
		case apEvPark:
			if en.Rec.TaskID == "" {
				st.RunPark = en.Rec.Reason
				continue
			}
			t := task(en.Rec)
			t.Open = false
			t.Parked, t.ParkReason, t.ParkWhy = true, en.Rec.Reason, en.Rec.Why
		case apEvUnpark:
			if en.Rec.TaskID == "" {
				st.RunPark = ""
				continue
			}
			t := task(en.Rec)
			t.Parked, t.Satisfied, t.Rounds, t.Last, t.Limit = false, false, 0, nil, en.Rec.Round
			t.Open = false
		case apEvReplan:
			st.Replans++
		case apEvPaused:
			pauses++
			st.Paused = true
		case apEvResumed:
			st.Paused = false
			st.Resumes++
			st.RunPark = ""
		case apEvStarted:
			st.RunPark = ""
		}
	}
	return st
}

func (e *Engine) apState(ctx context.Context, initiativeID string) (apState, error) {
	entries, err := e.apJournal(ctx, initiativeID)
	if err != nil {
		return apState{}, err
	}
	return apFold(entries), nil
}

// DriveOutcome is how a DriveAutopilot call ended.
type DriveOutcome string

const (
	// DriveComplete: the initiative is complete and FinishAutopilot ran.
	DriveComplete DriveOutcome = "complete"
	// DriveFailed: the initiative is failed.
	DriveFailed DriveOutcome = "failed"
	// DriveParked: nothing is left that autopilot may do. Reason says why; the
	// parked tasks are listed.
	DriveParked DriveOutcome = "parked"
	// DriveBusy: another operation holds the initiative.
	DriveBusy DriveOutcome = "busy"
)

// ParkedTask is a task autopilot stopped on.
type ParkedTask struct {
	Task   string                `json:"task"`
	Reason domain.JudgmentReason `json:"reason"`
	Why    string                `json:"why"`
}

// DriveResult is what DriveAutopilot reports.
type DriveResult struct {
	Outcome DriveOutcome          `json:"outcome"`
	Reason  domain.JudgmentReason `json:"reason,omitempty"`
	Why     string                `json:"why,omitempty"`
	Parked  []ParkedTask          `json:"parked,omitempty"`
	// Release is what happened to the release branch when the run completed.
	Release *ReleaseOutcome `json:"-"`
}

// errDriveStop carries a finished result out of a step.
type errDriveStop struct{ res *DriveResult }

func (e *errDriveStop) Error() string { return "autopilot: run ended: " + string(e.res.Outcome) }

// DriveAutopilot runs an initiative under autopilot until it is done (it then
// calls FinishAutopilot), failed, parked, or someone else has it. It claims the
// initiative for each step itself and leaves it at rest between steps, so the
// caller must not hold the claim.
//
// An error is returned for a failure of the run itself (the executor, the
// model, the database, a cancelled context); the daemon fails the initiative
// from it, or parks it at a spending cap. A task that cannot be finished is not
// an error: it is parked and the run goes on with the tasks that do not depend
// on it.
func (e *Engine) DriveAutopilot(ctx context.Context, initiativeID string) (*DriveResult, error) {
	if !e.snapshotConfig().cfg.Autopilot.Enabled {
		return nil, errors.New("workflow: autopilot is not enabled for this project (set autopilot.enabled)")
	}
	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if st.Paused {
		e.apAppend(ctx, initiativeID, apEvResumed, apRecord{Why: "the run continues after an interruption"})
	}
	e.apAppend(ctx, initiativeID, apEvStarted, apRecord{})

	prev := ""
	var waited time.Duration
	askedQuestions := map[string]bool{}
	for step := 0; step < apMaxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// At the start and after every step: a question or decision raised
		// mid-run (planning, execution) is answered like one at the start. Both
		// return at once when nothing is open.
		if msg := e.ConfigBroken(); msg != "" {
			return nil, fmt.Errorf("autopilot stopped: .idea-harness/harness.yaml no longer loads, so it would run on a config you have since changed; fix it (`idea config validate` names the problem), then `idea run --retry`: %s", msg)
		}
		e.apAnswerQuestionsOnce(ctx, initiativeID, askedQuestions)
		e.apResolveDecisions(ctx, initiativeID)
		act, err := e.NextAction(ctx, initiativeID)
		if err != nil {
			return nil, err
		}
		var res *DriveResult
		switch {
		case act == "advance":
			err = e.apAdvance(ctx, initiativeID)
		case act == "execute":
			err = e.apExecuteNext(ctx, initiativeID)
		case strings.HasPrefix(act, "gate "), strings.HasPrefix(act, "apply "), strings.HasPrefix(act, "review "):
			err = e.apSettleOpen(ctx, initiativeID)
		case act == "verify":
			if prev == "verify" {
				// The gate ran and the initiative is still not complete: what is
				// missing is evidence only a person can supply.
				why := "every task is done but the verification gate is not met; `idea verify` says what is missing"
				if unmet := e.apVerifyUnmet(ctx, initiativeID); unmet != "" {
					why = "every task is done but the verification gate is not met (" + oneLine(unmet, 300) + ")"
				}
				res, err = e.apParkRun(ctx, initiativeID, domain.JudgmentVerification, why)
			} else {
				err = e.apVerify(ctx, initiativeID)
			}
		case act == "done", act == "release":
			// release: complete, with the branch waiting on a person.
			// apFinish records that (merge skipped / release_gate) and ends.
			return e.apFinish(ctx, initiativeID)
		case act == "failed":
			ini, gerr := e.db.GetInitiative(ctx, initiativeID)
			if gerr != nil {
				return nil, gerr
			}
			return &DriveResult{Outcome: DriveFailed, Why: ini.FailureReason}, nil
		case act == "wait":
			res = &DriveResult{Outcome: DriveBusy}
		case act == "parked":
			res, err = e.apParkedResult(ctx, initiativeID)
		case act == "resolve prd-gate" || act == "resolve plan-gate":
			// The gate's stop, before the "resolve plan" prefix below: a plan
			// that passed its review has no defect to regenerate it for. Real
			// check 2026-12-01: plan_gate re-planned a converged plan once (a
			// wasted model call) before it parked.
			ini, gerr := e.db.GetInitiative(ctx, initiativeID)
			if gerr != nil {
				return nil, gerr
			}
			return &DriveResult{Outcome: DriveParked, Reason: ini.JudgmentReason, Why: apGateWhy(ini.JudgmentReason)}, nil
		case strings.HasPrefix(act, "resolve plan"):
			res, err = e.apReplan(ctx, initiativeID, act)
		case strings.HasPrefix(act, "resolve"):
			ini, gerr := e.db.GetInitiative(ctx, initiativeID)
			if gerr != nil {
				return nil, gerr
			}
			return &DriveResult{Outcome: DriveParked, Reason: ini.JudgmentReason,
				Why: "the initiative is waiting on a decision autopilot does not make (" + act + ")"}, nil
		default:
			return nil, fmt.Errorf("workflow: autopilot does not know the step %q", act)
		}
		var stop *errDriveStop
		if errors.As(err, &stop) {
			res, err = stop.res, nil
		}
		if err != nil {
			return nil, err
		}
		if res != nil && res.Outcome == DriveBusy {
			// Someone else (a person's execute, an apply) has the initiative. Wait
			// for them, for at most what the minute cap has left, then carry on;
			// ending here would leave the run with nobody driving it.
			if waited >= e.apBusyLimit(ctx, initiativeID) {
				return res, nil
			}
			if err := sleepCtx(ctx, apBusyBackoff); err != nil {
				return nil, err
			}
			waited += apBusyBackoff
			prev = ""
			continue
		}
		if res != nil {
			return res, nil
		}
		prev = act
	}
	return nil, fmt.Errorf("workflow: autopilot stopped after %d steps without finishing", apMaxSteps)
}

// apClaim takes the initiative for one step and returns the release. A claim
// that is refused means another operation has the initiative: the run ends as
// busy rather than fight over it.
func (e *Engine) apClaim(ctx context.Context, initiativeID string, from ...domain.InitiativeStatus) (func(), error) {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if err := e.db.ClaimInitiativeRunning(ctx, initiativeID, from...); err != nil {
		if errors.Is(err, store.ErrInitiativeNotClaimable) {
			return nil, &errDriveStop{res: &DriveResult{Outcome: DriveBusy}}
		}
		return nil, err
	}
	prior := ini.Status
	return func() {
		if err := e.db.ReleaseInitiativeClaim(context.WithoutCancel(ctx), initiativeID, prior, store.ActorOrchestrator); err != nil && e.log != nil {
			e.log.Warn("autopilot: could not release the initiative after a step", "initiative", initiativeID, "err", err)
		}
	}, nil
}

func (e *Engine) apAdvance(ctx context.Context, initiativeID string) error {
	// No release: Advance moves the initiative to its own resting status.
	if _, err := e.apClaim(ctx, initiativeID, domain.InitiativeApproved); err != nil {
		return err
	}
	_, err := e.Advance(apDrivingContext(ctx), initiativeID)
	return err
}

// apDriving marks a context as autopilot's own Advance (or re-plan), so the
// plan stages can settle the decisions the design stages just raised. A person
// running `idea advance` never carries it, so autopilot.enabled alone does not
// let autopilot decide inside a manual step.
type apDriving struct{}

func apDrivingContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, apDriving{}, true)
}

// apSettleBeforePlan resolves, under autopilot, the decisions the design stages
// raised, before the plan is written. Advance runs architecture, design,
// verification design, the plan and its review in one autopilot step, and
// autopilot used to settle decisions only between steps: in run 10, DEC-2
// (raised by architecture) stayed open while the plan cited it, and reached
// project_memory only after the plan review. With the plan gate on, the
// decisions stay open for a person, and the plan and its reviewer see them as
// open, with their recommendation. The gate is checked here, not left to
// apResolveDecisions: the initiative is claimed (running) during the step,
// which apPlanPhase does not count as the plan phase.
func (e *Engine) apSettleBeforePlan(ctx context.Context, initiativeID string) {
	if driving, _ := ctx.Value(apDriving{}).(bool); !driving || e.snapshotConfig().cfg.Autopilot.PlanGate {
		return
	}
	e.apResolveDecisions(ctx, initiativeID)
}

// apReplan regenerates a plan whose review blocked it, once, and parks the run
// when that did not help. The defects a re-plan is for are the structural ones
// the review's deterministic checks find (a dependency cycle, a task traced to
// no requirement, an unresolved dependency).
func (e *Engine) apReplan(ctx context.Context, initiativeID, act string) (*DriveResult, error) {
	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if st.Replans >= apReplans {
		return &DriveResult{Outcome: DriveParked, Reason: ini.JudgmentReason,
			Why: "the plan still has a defect after one automatic re-plan (" + act + "); `idea show plan` and `idea inbox --kind reviews` show it"}, nil
	}
	if _, err := e.apClaim(ctx, initiativeID, domain.InitiativeNeedsHumanJudgment); err != nil {
		return nil, err
	}
	e.apAppend(ctx, initiativeID, apEvReplan, apRecord{Reason: ini.JudgmentReason, Why: "the plan review blocked the plan"})
	_, err = e.RevisePlan(apDrivingContext(ctx), initiativeID)
	return nil, err
}

func (e *Engine) apVerify(ctx context.Context, initiativeID string) error {
	release, err := e.apClaim(ctx, initiativeID, domain.InitiativePlanApproved, domain.InitiativeNeedsHumanJudgment)
	if err != nil {
		return err
	}
	defer release()
	// Real run 12: a repo over 200 files calibrates to thorough rigor, which
	// gates the core quality dimensions, and only the HTTP endpoint ever
	// measured them. Every requirement verified, the gate read "not measured"
	// forever, and the run parked with an empty inbox. Autopilot measures a
	// gated dimension that is missing or stale before it runs the gate.
	if sc, err := e.QualityScorecard(ctx, initiativeID); err == nil && len(sc.GateUnmet) > 0 {
		if _, err := e.MeasureQuality(ctx, initiativeID); err != nil && e.log != nil {
			e.log.Warn("autopilot: could not measure quality", "initiative", initiativeID, "err", err)
		}
	}
	return e.VerifyInitiative(ctx, initiativeID)
}

// apVerifyUnmet says why the verification gate is still not met, for the
// park: the quality gates that are not satisfied, else the requirements not
// verified. "" when neither explains it.
func (e *Engine) apVerifyUnmet(ctx context.Context, initiativeID string) string {
	var why []string
	if sc, err := e.QualityScorecard(ctx, initiativeID); err == nil {
		for _, g := range sc.GateUnmet {
			why = append(why, "quality: "+g)
		}
	}
	if reqs, err := e.db.ListRequirements(ctx, initiativeID); err == nil {
		for _, r := range reqs {
			if r.Status != domain.RequirementVerified && r.Status != domain.RequirementWaived && r.Status != domain.RequirementRemoved {
				why = append(why, r.Code+" not verified")
			}
		}
	}
	return strings.Join(why, "; ")
}

func (e *Engine) apFinish(ctx context.Context, initiativeID string) (*DriveResult, error) {
	out, err := e.FinishAutopilot(ctx, initiativeID)
	if err != nil {
		// The work is done and verified; a merge that could not run is journaled
		// by finishRelease and left for RetryAutopilotMerge (S4's `idea release
		// approve` will call it).
		if e.log != nil {
			e.log.Warn("autopilot: could not finish the release", "initiative", initiativeID, "err", err)
		}
		why := "complete; the merge failed: " + err.Error()
		e.apAppend(ctx, initiativeID, apEvDone, apRecord{Outcome: "complete", Why: why})
		e.apAppend(ctx, initiativeID, apEvComplete, apRecord{Outcome: "complete", Why: why})
		e.apNotify(ctx, initiativeID, apEvReady, apRecord{Outcome: "complete", Why: why})
		return &DriveResult{Outcome: DriveComplete, Why: why}, nil
	}
	why := "complete"
	if out != nil {
		switch {
		case out.Merged:
			why = "merged " + out.Branch + " into " + out.StartBranch
		case out.Skipped != "":
			why = "complete; merge skipped: " + out.Skipped
		}
	}
	e.apAppend(ctx, initiativeID, apEvDone, apRecord{Outcome: "complete", Why: why})
	e.apAppend(ctx, initiativeID, apEvComplete, apRecord{Outcome: "complete", Why: why})
	e.apNotify(ctx, initiativeID, apEvReady, apRecord{Outcome: "complete", Why: why})
	return &DriveResult{Outcome: DriveComplete, Why: why, Release: out}, nil
}

// apTaskIsPending reports whether a task still has work to do.
func apTaskIsPending(t domain.Task) bool {
	return t.Status != domain.TaskDone && t.Status != domain.TaskCancelled && t.SupersededBy == ""
}

// apNextTask is the first runnable task that is not parked. A parked task
// stays proposed (it never became done), so nextReadyTask would keep returning
// it; its dependents never become ready on their own, because a dependency has
// to be applied.
func (e *Engine) apNextTask(ctx context.Context, initiativeID string, st apState) (*domain.Task, error) {
	ready, err := e.nextReadyTasks(ctx, initiativeID, 1<<20)
	if err != nil {
		return nil, err
	}
	for i := range ready {
		if t := st.Tasks[ready[i].ID]; t != nil && t.Parked {
			continue
		}
		return &ready[i], nil
	}
	return nil, nil
}

func (e *Engine) apExecuteNext(ctx context.Context, initiativeID string) error {
	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return err
	}
	task, err := e.apNextTask(ctx, initiativeID, st)
	if err != nil {
		return err
	}
	if task == nil {
		return nil // NextAction will say what is left
	}
	if reason, why, err := e.apCapReached(ctx, initiativeID, st); err != nil {
		return err
	} else if reason != "" {
		res, err := e.apParkRun(ctx, initiativeID, reason, why)
		if err != nil {
			return err
		}
		return &errDriveStop{res: res}
	}

	release, err := e.apClaim(ctx, initiativeID, domain.InitiativePlanApproved, domain.InitiativeNeedsHumanJudgment)
	if err != nil {
		return err
	}
	round := 1
	if t := st.Tasks[task.ID]; t != nil {
		round = t.Rounds + 1
	}
	e.apAppend(ctx, initiativeID, apEvRound, apRecord{Task: task.Code, TaskID: task.ID, Round: round})
	cs, err := e.executeTask(ctx, initiativeID, *task, false)
	release()
	if err != nil {
		return err
	}
	return e.apSettleOne(ctx, initiativeID, *task, cs.ID)
}

// apSettleOpen settles every change set still open: after a restart, or one
// whose automatic apply failed.
func (e *Engine) apSettleOpen(ctx context.Context, initiativeID string) error {
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return err
	}
	for _, cs := range sets {
		switch cs.Status {
		case domain.ChangeSetReviewRequired, domain.ChangeSetApproved, domain.ChangeSetConflicted:
		default:
			continue
		}
		task, err := e.db.GetTask(ctx, cs.TaskID)
		if err != nil {
			return err
		}
		if err := e.apSettleOne(ctx, initiativeID, *task, cs.ID); err != nil {
			return err
		}
	}
	return nil
}

// apSettleOne decides what becomes of one change set: applied, sent back to
// the agent, or its task parked. It is the fix loop.
func (e *Engine) apSettleOne(ctx context.Context, initiativeID string, task domain.Task, changeSetID string) error {
	release, err := e.apClaim(ctx, initiativeID, domain.InitiativePlanApproved, domain.InitiativeNeedsHumanJudgment)
	if err != nil {
		return err
	}
	defer release()

	ap := e.snapshotConfig().cfg.Autopilot
	cs, err := e.db.GetChangeSet(ctx, changeSetID)
	if err != nil {
		return err
	}
	applied := func(cs *domain.ChangeSet) error {
		st, err := e.apState(ctx, initiativeID)
		if err != nil {
			return err
		}
		round := 0
		if t := st.Tasks[task.ID]; t != nil {
			round = t.Rounds
		}
		e.apAppend(ctx, initiativeID, apEvResult, apRecord{Task: task.Code, TaskID: task.ID, ChangeSet: cs.HumanID, Round: round, Outcome: apOutcomeApplied})
		return nil
	}
	if cs.Status == domain.ChangeSetApplied {
		return applied(cs)
	}

	// A review that never completed is retried before it is held against the
	// change set.
	for attempt := 0; cs.Status == domain.ChangeSetReviewRequired && !cs.ReviewCompleted() && attempt < apReviewRetries; attempt++ {
		if err := sleepCtx(ctx, time.Duration(attempt+1)*apReviewBackoff); err != nil {
			return err
		}
		if err := e.RerunChangeSetReview(ctx, initiativeID, cs.ID); err != nil && e.log != nil {
			e.log.Warn("autopilot: the change-set review could not be re-run", "change_set", cs.HumanID, "err", err)
		}
		if cs, err = e.db.GetChangeSet(ctx, changeSetID); err != nil {
			return err
		}
	}

	a, err := e.assessChangeSet(ctx, cs)
	if err != nil {
		return err
	}
	if a.Park != "" {
		return e.apParkTask(ctx, initiativeID, task, cs, a.Park, a.Why, a.Signals)
	}

	if ok, why, err := e.apSatisfiedNoOp(ctx, cs, a); err != nil {
		return err
	} else if ok {
		return e.apMarkSatisfied(ctx, initiativeID, task, cs, why)
	}

	signals := append([]string(nil), a.Signals...)
	if a.Clean && cs.Status == domain.ChangeSetReviewRequired {
		if err := e.db.TransitionChangeSet(ctx, cs.ID, domain.ChangeSetReviewRequired, domain.ChangeSetApproved, store.ActorAutopilot); err != nil {
			return err
		}
		cs.Status = domain.ChangeSetApproved
	}
	if cs.Status == domain.ChangeSetApproved && a.Clean {
		// The change set is approved, and was not applied when it was approved
		// (a restart, or an apply that failed). Apply it once more.
		if aerr := e.ApplyChangeSet(ctx, initiativeID, cs.ID); aerr != nil && ctx.Err() != nil {
			return aerr
		}
		if cs, err = e.db.GetChangeSet(ctx, changeSetID); err != nil {
			return err
		}
		if cs.Status == domain.ChangeSetApplied {
			return applied(cs)
		}
		// The apply re-sweeps the patch, so what it refused for may be a hard
		// stop (a credential found at the apply boundary): that parks, it is
		// not a fix round.
		if again, aerr := e.assessChangeSet(ctx, cs); aerr == nil && again.Park != "" {
			return e.apParkTask(ctx, initiativeID, task, cs, again.Park, again.Why, again.Signals)
		}
		signals = append(signals, "finding:apply_failed")
	}
	if cs.Status == domain.ChangeSetConflicted {
		signals = append(signals, "finding:apply_conflict")
	}
	signals = apDedupe(signals)
	if len(signals) == 0 {
		signals = []string{"finding:unknown"}
	}

	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return err
	}
	t := st.Tasks[task.ID]
	if t == nil {
		t = &apTaskState{Rounds: 1}
	}
	switch {
	case t.Rounds >= 2 && len(t.Last) > 0 && apSubset(t.Last, signals):
		return e.apParkTask(ctx, initiativeID, task, cs, domain.JudgmentFixRoundsExhausted,
			fmt.Sprintf("no progress: round %d failed the same way as the round before: %s", t.Rounds, apFailureText(a.Summary, signals)), signals)
	case t.Rounds >= t.roundLimit(ap.RoundsPerTask()):
		return e.apParkTask(ctx, initiativeID, task, cs, domain.JudgmentFixRoundsExhausted,
			fmt.Sprintf("%d of %d rounds used and %s is still failing: %s", t.Rounds, t.roundLimit(ap.RoundsPerTask()), cs.HumanID, apFailureText(a.Summary, signals)), signals)
	}
	if err := e.apSendBack(ctx, initiativeID, task, cs); err != nil {
		return err
	}
	e.apAppend(ctx, initiativeID, apEvResult, apRecord{Task: task.Code, TaskID: task.ID, ChangeSet: cs.HumanID, Round: t.Rounds, Outcome: apOutcomeFix, Signals: signals})
	return nil
}

// apSendBack closes a change set that is not going to be applied so the task
// can run again: the change set is rejected, its blocking findings are closed
// as rejected by autopilot (they stay listed for the next brief, and they no
// longer hold the completion gate), and the task is reopened.
func (e *Engine) apSendBack(ctx context.Context, initiativeID string, task domain.Task, cs *domain.ChangeSet) error {
	ctx = context.WithoutCancel(ctx)
	switch cs.Status {
	case domain.ChangeSetReviewRequired, domain.ChangeSetApproved, domain.ChangeSetConflicted, domain.ChangeSetChecksRunning:
		if err := e.db.TransitionChangeSet(ctx, cs.ID, cs.Status, domain.ChangeSetRejected, store.ActorAutopilot); err != nil {
			return err
		}
	}
	findings, err := e.db.ListFindingsByTarget(ctx, "change_set", cs.ID)
	if err != nil {
		return err
	}
	for _, f := range findings {
		if f.Advisory || !f.Severity.Blocking() || f.ResolvesBlocking() || f.Disposition != "" {
			continue
		}
		if err := e.db.SetFindingDisposition(ctx, f.ID, domain.DispositionRejected, store.ActorAutopilot); err != nil {
			return err
		}
	}
	return e.db.SetTaskStatus(ctx, task.ID, domain.TaskProposed)
}

// apParkTask stops work on one task. Its change set is closed so it does not
// hold up the tasks that do not depend on it; those go on.
func (e *Engine) apParkTask(ctx context.Context, initiativeID string, task domain.Task, cs *domain.ChangeSet, reason domain.JudgmentReason, why string, signals []string) error {
	if cs != nil {
		if err := e.apSendBack(ctx, initiativeID, task, cs); err != nil {
			return err
		}
	}
	st, _ := e.apState(ctx, initiativeID)
	round := 0
	if t := st.Tasks[task.ID]; t != nil {
		round = t.Rounds
	}
	csRef := ""
	if cs != nil {
		csRef = cs.HumanID
	}
	e.apAppend(ctx, initiativeID, apEvResult, apRecord{Task: task.Code, TaskID: task.ID, ChangeSet: csRef, Round: round, Outcome: apOutcomeParked, Signals: signals})
	e.apAppend(ctx, initiativeID, apEvPark, apRecord{Task: task.Code, TaskID: task.ID, ChangeSet: csRef, Round: round, Reason: reason, Why: why, Signals: signals})
	e.apNotify(ctx, initiativeID, apParkEvent(reason), apRecord{Task: task.Code, TaskID: task.ID, ChangeSet: csRef, Reason: reason, Why: task.Code + ": " + why})
	if e.log != nil {
		e.log.Warn("autopilot parked a task", "initiative", initiativeID, "task", task.Code, "reason", reason, "why", why)
	}
	return nil
}

// UnparkAutopilotTask lets autopilot work on a parked task again, with a fresh
// set of rounds. It is what resolving a parked task calls. taskRef is a task
// code (TASK-n) or id.
func (e *Engine) UnparkAutopilotTask(ctx context.Context, initiativeID, taskRef string) error {
	return e.UnparkAutopilotTaskRounds(ctx, initiativeID, taskRef, 0)
}

// UnparkAutopilotTaskRounds is UnparkAutopilotTask with a limit on how many
// rounds the task may use next: `idea resolve` and the resume endpoint give a
// parked task one more round, not the whole cap again, so a task that cannot
// be fixed does not loop. Zero means the configured max_rounds_per_task.
func (e *Engine) UnparkAutopilotTaskRounds(ctx context.Context, initiativeID, taskRef string, rounds int) error {
	tasks, err := e.db.ListTasks(ctx, initiativeID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.ID == taskRef || strings.EqualFold(t.Code, taskRef) {
			e.apAppendAs(ctx, initiativeID, apEvUnpark, apRecord{Task: t.Code, TaskID: t.ID, Round: rounds}, store.HumanActor)
			return nil
		}
	}
	return fmt.Errorf("workflow: initiative %s has no task %q", initiativeID, taskRef)
}

// apParkedResult ends a run in which every task left is parked or waiting on
// one, leaving the initiative on needs_human_judgment so it shows up as such.
func (e *Engine) apParkedResult(ctx context.Context, initiativeID string) (*DriveResult, error) {
	st, err := e.apState(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	reason, why := apFirstPark(st)
	if reason == "" {
		reason, why = domain.JudgmentFixRoundsExhausted, "the tasks left cannot run"
	}
	// Each of these tasks announced its own park; the run ending is not news.
	return e.apParkRunNotify(ctx, initiativeID, reason, why, false)
}

func apFirstPark(st apState) (domain.JudgmentReason, string) {
	codes := make([]string, 0, len(st.Tasks))
	byCode := map[string]*apTaskState{}
	for _, t := range st.Tasks {
		if t.Parked {
			codes = append(codes, t.Code)
			byCode[t.Code] = t
		}
	}
	sort.Strings(codes)
	if len(codes) == 0 {
		return "", ""
	}
	t := byCode[codes[0]]
	return t.ParkReason, codes[0] + ": " + t.ParkWhy
}

// apParkRun ends the run: the initiative goes to needs_human_judgment with the
// reason (a spending cap parks through the budget's own record, so raising the
// cap puts it back). The tasks that finished stay finished.
func (e *Engine) apParkRun(ctx context.Context, initiativeID string, reason domain.JudgmentReason, why string) (*DriveResult, error) {
	return e.apParkRunNotify(ctx, initiativeID, reason, why, true)
}

func (e *Engine) apParkRunNotify(ctx context.Context, initiativeID string, reason domain.JudgmentReason, why string, notify bool) (*DriveResult, error) {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	if ini.Status != domain.InitiativeNeedsHumanJudgment || ini.JudgmentReason != reason {
		release, err := e.apClaim(ctx, initiativeID, domain.InitiativePlanApproved, domain.InitiativeNeedsHumanJudgment, domain.InitiativeApproved)
		if err != nil {
			return nil, err
		}
		_ = release // the park below moves the initiative off running
		if reason == domain.JudgmentBudget {
			err = e.db.ParkForBudget(context.WithoutCancel(ctx), initiativeID, string(domain.InitiativePlanApproved), why)
		} else {
			err = e.db.NeedsHumanJudgment(context.WithoutCancel(ctx), initiativeID, reason, store.ActorAutopilot)
		}
		if err != nil {
			return nil, err
		}
	}
	e.apAppend(ctx, initiativeID, apEvPark, apRecord{Reason: reason, Why: why})
	if notify {
		e.apNotify(ctx, initiativeID, apParkEvent(reason), apRecord{Reason: reason, Why: why})
	}
	res := &DriveResult{Outcome: DriveParked, Reason: reason, Why: why}
	if st, err := e.apState(ctx, initiativeID); err == nil {
		res.Parked = e.apParkedList(st)
	}
	return res, nil
}

func (e *Engine) apParkedList(st apState) []ParkedTask {
	var out []ParkedTask
	for _, t := range st.Tasks {
		if t.Parked {
			out = append(out, ParkedTask{Task: t.Code, Reason: t.ParkReason, Why: t.ParkWhy})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Task < out[j].Task })
	return out
}

// apCapReached is the brake. It is checked before every round, so a round that
// starts under a cap finishes, and the overshoot is at most that round:
//
//   - max_rounds_per_release: rounds so far, all tasks together;
//   - max_release_minutes: the wall time of the agent runs so far (the sum of
//     the implementer runs' durations; model calls and checks are not counted,
//     and a run that was killed before it recorded a duration is not either);
//   - the measured-dollar budget (budget.default_initiative_usd or the
//     initiative's own cap), which parks as budget_exceeded.
func (e *Engine) apCapReached(ctx context.Context, initiativeID string, st apState) (domain.JudgmentReason, string, error) {
	ap := e.snapshotConfig().cfg.Autopilot
	tasks, err := e.db.ListTasks(ctx, initiativeID)
	if err != nil {
		return "", "", err
	}
	n := 0
	for _, t := range tasks {
		if t.Status != domain.TaskCancelled && t.SupersededBy == "" {
			n++
		}
	}
	if limit := ap.RoundsPerRelease(n); st.TotalRounds >= limit {
		return domain.JudgmentCapHit, fmt.Sprintf("the release used its %d rounds (max_rounds_per_release)", limit), nil
	}
	mins, err := e.apAgentMinutes(ctx, initiativeID)
	if err != nil {
		return "", "", err
	}
	if limit := ap.ReleaseMinutes(); mins >= float64(limit) {
		return domain.JudgmentCapHit, fmt.Sprintf("the agent has run %.1f of %d minutes (max_release_minutes)", mins, limit), nil
	}
	if b, err := e.BudgetStatus(ctx, initiativeID); err == nil && b.CapUSD != nil && b.Exceeded {
		return domain.JudgmentBudget, fmt.Sprintf("$%.4f of $%.2f spent (budget)", b.SpentUSD, *b.CapUSD), nil
	}
	return "", "", nil
}

// apAgentMinutes is the wall time of the initiative's coding-agent runs.
func (e *Engine) apAgentMinutes(ctx context.Context, initiativeID string) (float64, error) {
	stats, err := e.db.ListAgentRunStats(ctx, initiativeID)
	if err != nil {
		return 0, err
	}
	return float64(stats.DurationMS) / 60000, nil
}

func apDedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// apSubset reports whether every name in sub is in all.
func apSubset(sub, all []string) bool {
	in := make(map[string]bool, len(all))
	for _, s := range all {
		in[s] = true
	}
	for _, s := range sub {
		if !in[s] {
			return false
		}
	}
	return true
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// MarkAutopilotPaused journals that a run was interrupted (a daemon restart),
// so the next DriveAutopilot says it resumed. The caller releases the claim.
func (e *Engine) MarkAutopilotPaused(ctx context.Context, initiativeID, why string) {
	e.apNotify(ctx, initiativeID, apEvPaused, apRecord{Why: why})
}

// Report ----------------------------------------------------------------------

// AutopilotCommit is one applied change set's commit in the release.
type AutopilotCommit struct {
	Task      string `json:"task"`
	ChangeSet string `json:"change_set"`
	SHA       string `json:"sha,omitempty"`
}

// AutopilotDecided is one question or decision autopilot answered.
type AutopilotDecided struct {
	Kind   string `json:"kind"` // "decision" or "question"
	Item   string `json:"item"` // DEC-n, or the question's text
	Chosen string `json:"chosen"`
}

// AutopilotSatisfied is one task closed as satisfied with nothing to change.
type AutopilotSatisfied struct {
	Task      string `json:"task"`
	ChangeSet string `json:"change_set,omitempty"`
	Why       string `json:"why"`
}

// AutopilotReport is what a run did, from the journal and the run records: the
// data the run report (S4) prints.
type AutopilotReport struct {
	// RoundsPerTask is by task code; Rounds is their sum.
	RoundsPerTask map[string]int `json:"rounds_per_task"`
	Rounds        int            `json:"rounds"`
	Parked        []ParkedTask   `json:"parked"`
	Replans       int            `json:"replans"`
	Resumes       int            `json:"resumes"`
	// AgentMinutes is the wall time of the coding-agent runs. SpendUSD is the
	// measured spend (model calls plus whatever the agent reported). When the
	// agent reported no cost its minutes are UnmeasuredAgentMinutes: the money
	// they cost is not in SpendUSD.
	AgentMinutes           float64           `json:"agent_minutes"`
	SpendUSD               float64           `json:"spend_usd"`
	AgentSpendMeasured     bool              `json:"agent_spend_measured"`
	UnmeasuredAgentMinutes float64           `json:"unmeasured_agent_minutes"`
	Commits                []AutopilotCommit `json:"commits"`
	// ManualCriteria are the criteria still waiting on a person ("needs you"):
	// those whose newest evidence is needs_manual and that nothing has passed.
	ManualCriteria []ManualCriterion `json:"manual_criteria"`
	// Caps are the limits the run ran under.
	MaxRoundsPerTask int `json:"max_rounds_per_task"`
	MaxRounds        int `json:"max_rounds"`
	MaxMinutes       int `json:"max_minutes"`

	// The rest is what the run report prints (autopilot_report.go).
	Branch       string              `json:"branch"`
	StartBranch  string              `json:"start_branch"`
	Requirements []ReportRequirement `json:"requirements"`
	Hotspots     ReportHotspots      `json:"hotspots"`
	// Merge is how the release branch ended: nil while the run has not
	// finished (nothing was decided yet).
	Merge *ReleaseMerge `json:"merge"`
	// Decided is what autopilot answered on its own (open questions and
	// decisions), in the order it did, so a person can audit it.
	Decided []AutopilotDecided `json:"decided"`
	// Satisfied are the tasks autopilot closed with nothing to change because
	// the requirements they implement were already satisfied.
	Satisfied []AutopilotSatisfied `json:"satisfied"`
	// InboxCount is how many open items wait for a person.
	InboxCount int `json:"inbox_count"`
	// Demo is true on the demo provider: the output is synthetic.
	Demo bool `json:"demo"`
	// CommitsUnsigned is always true: harness commits are made with
	// commit.gpgsign=false, so they carry no signature.
	CommitsUnsigned bool `json:"commits_unsigned"`
	// TestCountDelta is test functions added minus test functions removed
	// across the release's applied change sets, or nil when it could not be
	// counted. Mirrors Hotspots.TestCountDelta.
	TestCountDelta *int `json:"test_count_delta"`
	// Warnings are things the run's setup told the person and nothing else
	// shows, for example uncommitted work in the checkout that is not in the
	// release branch (the worktree starts from HEAD).
	Warnings []string `json:"warnings"`
	// Summary is the report in one line, for a notification.
	Summary string `json:"summary"`
}

// ManualCriterion is one acceptance criterion a person has to decide.
type ManualCriterion struct {
	Requirement  string `json:"requirement"`
	Key          string `json:"key"`
	Text         string `json:"text"`
	ManualReason string `json:"manual_reason,omitempty"`
}

// AutopilotReport reads a run's report data.
func (e *Engine) AutopilotReport(ctx context.Context, initiativeID string) (*AutopilotReport, error) {
	entries, err := e.apJournal(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	return e.reportFrom(ctx, initiativeID, entries)
}

// reportFrom builds the report from a journal that is already read: one
// request reads the event log once.
func (e *Engine) reportFrom(ctx context.Context, initiativeID string, entries []apEntry) (*AutopilotReport, error) {
	rep, err := e.reportBaseFrom(ctx, initiativeID, entries)
	if err != nil {
		return nil, err
	}
	if err := e.fillReport(ctx, initiativeID, rep, entries); err != nil {
		return nil, err
	}
	rep.Warnings = releaseWarnings(entries)
	return rep, nil
}

// reportBaseFrom is the part of the report that comes from the journal, the
// tasks and the spend. The inbox is built on it, so it must not build the
// inbox itself.
func (e *Engine) reportBaseFrom(ctx context.Context, initiativeID string, entries []apEntry) (*AutopilotReport, error) {
	st := apFold(entries)
	rep := &AutopilotReport{
		RoundsPerTask: map[string]int{}, Rounds: st.TotalRounds, Replans: st.Replans, Resumes: st.Resumes,
		Parked: e.apParkedList(st), Commits: []AutopilotCommit{},
	}
	if rep.Parked == nil {
		rep.Parked = []ParkedTask{}
	}
	rep.Decided = []AutopilotDecided{}
	rep.Satisfied = []AutopilotSatisfied{}
	for _, en := range entries {
		if en.Type == apEvSatisfied {
			rep.Satisfied = append(rep.Satisfied, AutopilotSatisfied{Task: en.Rec.Task, ChangeSet: en.Rec.ChangeSet, Why: en.Rec.Why})
		}
		if en.Type == apEvDecided {
			rep.Decided = append(rep.Decided, AutopilotDecided{Kind: en.Rec.Kind, Item: en.Rec.Item, Chosen: en.Rec.Chosen})
		}
	}
	for _, t := range st.Tasks {
		if t.Code != "" {
			rep.RoundsPerTask[t.Code] = t.Rounds
		}
	}
	tasks, err := e.db.ListTasks(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	codes := map[string]string{}
	live := 0
	for _, t := range tasks {
		codes[t.ID] = t.Code
		if t.Status != domain.TaskCancelled && t.SupersededBy == "" {
			live++
		}
	}
	ap := e.snapshotConfig().cfg.Autopilot
	rep.MaxRoundsPerTask, rep.MaxRounds, rep.MaxMinutes = ap.RoundsPerTask(), ap.RoundsPerRelease(live), ap.ReleaseMinutes()

	if rep.AgentMinutes, err = e.apAgentMinutes(ctx, initiativeID); err != nil {
		return nil, err
	}
	if b, err := e.BudgetStatus(ctx, initiativeID); err == nil {
		rep.SpendUSD = b.SpentUSD
		rep.AgentSpendMeasured = !b.AgentNotCounted
		if b.AgentNotCounted {
			rep.UnmeasuredAgentMinutes = rep.AgentMinutes
		}
	}
	rep.ManualCriteria = []ManualCriterion{}
	reqs, err := e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved || r.Status == domain.RequirementWaived {
			continue
		}
		manual, err := e.awaitingPersonCriteria(ctx, r)
		if err != nil {
			return nil, err
		}
		passed, err := e.db.PassedCriterionKeys(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		skipped := e.verifySkipNotes(ctx, r)
		for i, ac := range r.AcceptanceCriteria {
			key := domain.CriterionKey(r.ID, i)
			if manual[key] && !passed[key] {
				reason := ac.ManualReason
				if reason == "" && ac.MachineCheckable() {
					reason = skipped[key]
				}
				rep.ManualCriteria = append(rep.ManualCriteria, ManualCriterion{
					Requirement: r.Code, Key: key,
					Text:         strings.TrimSpace(ac.Metric + " " + ac.Target + " " + ac.Condition),
					ManualReason: reason,
				})
			}
		}
	}
	sets, err := e.db.ListChangeSets(ctx, initiativeID)
	if err != nil {
		return nil, err
	}
	for _, cs := range sets {
		if cs.Status == domain.ChangeSetApplied && cs.GitCommitSHA != "" {
			rep.Commits = append(rep.Commits, AutopilotCommit{Task: codes[cs.TaskID], ChangeSet: cs.HumanID, SHA: cs.GitCommitSHA})
		}
	}
	return rep, nil
}

// ResumeCapParked puts back to work every initiative that autopilot parked at a
// cap (cap_hit, or budget_exceeded) which the current config and budget no
// longer reach, and returns their ids; the daemon starts a driver for each. The
// round count is the journal's and is kept. Call it after anything that can
// raise a cap: a config reload, a budget change.
func (e *Engine) ResumeCapParked(ctx context.Context) ([]string, error) {
	inis, err := e.db.ListInitiatives(ctx)
	if err != nil {
		return nil, err
	}
	var resumed []string
	for _, ini := range inis {
		if ini.Status != domain.InitiativeNeedsHumanJudgment {
			continue
		}
		switch ini.JudgmentReason {
		case domain.JudgmentCapHit:
			st, err := e.apState(ctx, ini.ID)
			if err != nil {
				return resumed, err
			}
			if reason, _, err := e.apCapReached(ctx, ini.ID, st); err != nil {
				return resumed, err
			} else if reason != "" {
				continue
			}
			if err := e.db.TransitionInitiative(ctx, ini.ID, domain.InitiativePlanApproved, store.ActorOrchestrator,
				domain.InitiativeNeedsHumanJudgment); err != nil {
				continue
			}
			e.apAppend(ctx, ini.ID, apEvUnpark, apRecord{Why: "a cap was raised"})
		case domain.JudgmentBudget:
			if b, err := e.BudgetStatus(ctx, ini.ID); err != nil || b.Exceeded {
				continue
			}
			if ok, err := e.db.ResumeFromBudget(ctx, ini.ID, ""); err != nil || !ok {
				continue
			}
		default:
			continue
		}
		resumed = append(resumed, ini.ID)
	}
	return resumed, nil
}

// AutopilotEnabled reports the project's autopilot switch, for the daemon.
func (e *Engine) AutopilotEnabled() bool { return e.snapshotConfig().cfg.Autopilot.Enabled }

// AutopilotConfig is the project's autopilot section, for the daemon.
func (e *Engine) AutopilotConfig() config.AutopilotConfig { return e.snapshotConfig().cfg.Autopilot }

// apFailureText is what a park reason says failed: the assessment's summary
// in words when it has one, else the raw signals (an apply that failed, a
// conflict, a no-op), which name what happened well enough.
func apFailureText(summary, signals []string) string {
	var extra []string
	for _, sg := range signals {
		switch sg {
		case "finding:apply_failed", "finding:apply_conflict", "finding:no_op", "finding:review_unavailable", "finding:unknown":
			extra = append(extra, strings.TrimPrefix(sg, "finding:"))
		}
	}
	if len(summary) == 0 {
		return strings.Join(signals, ", ")
	}
	return strings.Join(append(append([]string(nil), summary...), extra...), "; ")
}

// apGateWhy says what a gate stop waits for, for the run's park record and
// its status line: the artifact passed its review, and the project's gate
// keeps the approval for a person.
func apGateWhy(reason domain.JudgmentReason) string {
	switch reason {
	case domain.JudgmentPRDGate:
		return "autopilot.prd_gate is on: the PRD passed its review and waits for your approval (`idea approve PRD`, or `idea reject PRD` to regenerate it)"
	case domain.JudgmentPlanGate:
		return "autopilot.plan_gate is on: the plan passed its review and waits for your approval (`idea approve PLAN`, or `idea reject PLAN` to regenerate it)"
	}
	return ""
}
