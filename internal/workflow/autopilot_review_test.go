package workflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/executor"
	"github.com/devarispbrown/idea-harness/internal/fsdiff"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// Regression tests for the independent review of slice S3.

// A cap that was parked on and is then raised lets the run continue, with the
// rounds it already used kept (review #1).
func TestAutopilotCapRaisedResumes(t *testing.T) {
	ctx := context.Background()

	t.Run("a dollar cap", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		f.fp.EnqueueCost("implementation_brief", 0.60)
		if err := f.db.SetInitiativeBudgetCap(ctx, f.iniID, capUSD(0.50), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := f.eng.DriveAutopilot(ctx, f.iniID); !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("DriveAutopilot = %v, want the budget stop", err)
		}
		if res := f.drive(); res.Reason != domain.JudgmentBudget {
			t.Fatalf("reason = %q, want budget_exceeded", res.Reason)
		}
		// Nothing to resume while the cap stands.
		if ids, err := f.eng.ResumeCapParked(ctx); err != nil || len(ids) != 0 {
			t.Fatalf("ResumeCapParked = %v, %v with the cap still reached", ids, err)
		}
		if err := f.db.SetInitiativeBudgetCap(ctx, f.iniID, capUSD(5), ""); err != nil {
			t.Fatal(err)
		}
		ids, err := f.eng.ResumeCapParked(ctx)
		if err != nil || len(ids) != 1 || ids[0] != f.iniID {
			t.Fatalf("ResumeCapParked = %v, %v; want the parked initiative", ids, err)
		}
		if res := f.drive(); res.Outcome != DriveComplete {
			t.Fatalf("after raising the cap: %s (%s)", res.Outcome, res.Why)
		}
	})

	t.Run("max_release_minutes", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxReleaseMinutes: 1}, []string{"A", "B"}, nil)
		f.recordAgentRun(120_000)
		if res := f.drive(); res.Reason != domain.JudgmentCapHit {
			t.Fatalf("reason = %q, want cap_hit", res.Reason)
		}
		cfg := f.eng.snapshotConfig()
		if ids, _ := f.eng.ResumeCapParked(ctx); len(ids) != 0 {
			t.Fatal("resumed with the cap unchanged")
		}
		c := cfg.cfg
		c.Autopilot.MaxReleaseMinutes = 30
		f.eng.Reload(c, cfg.registry, nil, cfg.blobs, nil)
		ids, err := f.eng.ResumeCapParked(ctx)
		if err != nil || len(ids) != 1 {
			t.Fatalf("ResumeCapParked = %v, %v", ids, err)
		}
		if res := f.drive(); res.Outcome != DriveComplete {
			t.Fatalf("after raising max_release_minutes: %s (%s)", res.Outcome, res.Why)
		}
	})

	t.Run("max_rounds_per_release keeps the round count", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerRelease: 1}, []string{"A", "B"}, nil)
		if res := f.drive(); res.Reason != domain.JudgmentCapHit {
			t.Fatalf("reason = %q", res.Reason)
		}
		cfg := f.eng.snapshotConfig()
		c := cfg.cfg
		c.Autopilot.MaxRoundsPerRelease = 5
		f.eng.Reload(c, cfg.registry, nil, cfg.blobs, nil)
		if ids, _ := f.eng.ResumeCapParked(ctx); len(ids) != 1 {
			t.Fatalf("resumed %v", ids)
		}
		if res := f.drive(); res.Outcome != DriveComplete {
			t.Fatalf("outcome %s", res.Outcome)
		}
		if f.attempts["A"] != 1 {
			t.Fatalf("A ran %d times; the round it already used must not be repeated", f.attempts["A"])
		}
		if rep := f.report(); rep.Rounds != 2 {
			t.Fatalf("rounds = %d, want 2 (kept, not reset)", rep.Rounds)
		}
	})
}

// A claim held by someone else does not end the run: the driver waits and then
// carries on (review #3).
func TestAutopilotBusyClaimWaits(t *testing.T) {
	ctx := context.Background()
	apBusyBackoff = 10 * time.Millisecond
	t.Cleanup(func() { apBusyBackoff = 5 * time.Second })
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	// A person's execute holds the initiative.
	if err := f.db.ClaimInitiativeRunning(ctx, f.iniID, domain.InitiativePlanApproved); err != nil {
		t.Fatal(err)
	}
	var drivers, maxDrivers atomic.Int32
	done := make(chan *DriveResult, 1)
	go func() {
		n := drivers.Add(1)
		if n > maxDrivers.Load() {
			maxDrivers.Store(n)
		}
		res, err := f.eng.DriveAutopilot(ctx, f.iniID)
		drivers.Add(-1)
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	select {
	case res := <-done:
		t.Fatalf("the driver gave up while the initiative was busy: %+v", res)
	case <-time.After(150 * time.Millisecond):
	}
	if err := f.db.ReleaseInitiativeClaim(ctx, f.iniID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.Outcome != DriveComplete {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the driver never resumed after the claim was released")
	}
	if maxDrivers.Load() != 1 {
		t.Fatalf("%d drivers at once", maxDrivers.Load())
	}
}

// The no-progress rule compares what failed, not how it was filed (review #2).
func TestAutopilotNoProgressUsesIdentity(t *testing.T) {
	t.Run("tests that pass on round 3 complete", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		f.tests = func(_ string, n int) bool { return n != 1 }
		f.build = func(_ string, n int) bool { return n != 2 }
		res := f.drive()
		if res.Outcome != DriveComplete || f.attempts["A"] != 3 {
			t.Fatalf("outcome %s after %d runs (%s); three attempts were allowed", res.Outcome, f.attempts["A"], res.Why)
		}
	})
	t.Run("different findings in each round do not park", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		f.fp.EnqueueResponse("change_set_review", blockingReview("correctness", "the header row is missing"))
		f.fp.EnqueueResponse("change_set_review", blockingReview("correctness", "quotes are not escaped"))
		res := f.drive()
		if res.Outcome != DriveComplete || f.attempts["A"] != 3 {
			t.Fatalf("outcome %s after %d runs (%s); the failures changed each round", res.Outcome, f.attempts["A"], res.Why)
		}
	})
	t.Run("the same finding reworded only by numbers is the same finding", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 5}, []string{"A"}, nil)
		f.fp.EnqueueResponse("change_set_review", blockingReview("correctness", "off by one at line 12"))
		f.fp.EnqueueResponse("change_set_review", blockingReview("correctness", "off by one at line 14"))
		res := f.drive()
		if res.Outcome != DriveParked || f.attempts["A"] != 2 {
			t.Fatalf("outcome %s after %d runs; want parked at round 2", res.Outcome, f.attempts["A"])
		}
	})
}

// A failed apply that turns out to be a hard stop parks the task; it is not
// another fix round (review #5).
func TestAutopilotFailedApplyHardStopParks(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	task := *f.tasks["A"]
	if err := f.db.SetTaskStatus(ctx, task.ID, domain.TaskDone); err != nil {
		t.Fatal(err)
	}
	if _, err := f.eng.EnsureAutopilotWorkspace(ctx, f.iniID); err != nil {
		t.Fatal(err)
	}
	// A patch whose content carries a credential the execute-time sweep never saw.
	digest, err := f.eng.contentBlobs().Put([]byte("aws_access_key_id = AKIAIOSFODNN7EXAMPLE\naws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\n"))
	if err != nil {
		t.Fatal(err)
	}
	patch, err := f.eng.persistPatch(fsdiff.Patch{BaseSnapshotDigest: "base", Files: []domain.FileChange{{Path: "leak.txt", Digest: digest, ChangeType: domain.FileAdded}}})
	if err != nil {
		t.Fatal(err)
	}
	cs := &domain.ChangeSet{InitiativeID: f.iniID, TaskID: task.ID, PatchDigest: patch, BaseSnapshotID: "base", Status: domain.ChangeSetDraft}
	if err := f.db.CreateChangeSet(ctx, cs); err != nil {
		t.Fatal(err)
	}
	for _, st := range [][2]domain.ChangeSetStatus{
		{domain.ChangeSetDraft, domain.ChangeSetChecksRunning}, {domain.ChangeSetChecksRunning, domain.ChangeSetReviewRequired}} {
		if err := f.db.TransitionChangeSet(ctx, cs.ID, st[0], st[1], "t"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.SetChangeSetReview(ctx, cs.ID, "run", "t"); err != nil {
		t.Fatal(err)
	}
	f.apAppendRound(task)
	if err := f.eng.apSettleOne(ctx, f.iniID, task, cs.ID); err != nil {
		t.Fatal(err)
	}
	rep := f.report()
	if len(rep.Parked) != 1 || rep.Parked[0].Reason != domain.JudgmentHardStop {
		t.Fatalf("parked = %+v; a credential found at apply is a hard stop", rep.Parked)
	}
	if f.attempts["A"] != 0 {
		t.Fatal("the task went back to the agent")
	}
}

func (f *apFix) apAppendRound(task domain.Task) {
	f.eng.apAppend(context.Background(), f.iniID, apEvRound, apRecord{Task: task.Code, TaskID: task.ID, Round: 1})
}

// A run that fails still took wall time, and the minute cap counts it (review #6).
type failingAgent struct {
	executor.Executor
	d time.Duration
}

func (x *failingAgent) Start(ctx context.Context, req executor.Request) (executor.Attempt, error) {
	time.Sleep(x.d)
	return executor.Attempt{}, errors.New("the agent could not start")
}

func TestAutopilotCountsFailedAgentMinutes(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	f.eng.testWrapExecutor = func(ex executor.Executor) executor.Executor {
		return &failingAgent{Executor: ex, d: 60 * time.Millisecond}
	}
	if _, err := f.eng.Execute(ctx, f.iniID); err == nil {
		t.Fatal("the failing agent did not fail the run")
	}
	stats, err := f.db.ListAgentRunStats(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Runs != 1 || stats.DurationMS < 50 {
		t.Fatalf("agent run stats = %+v; the failed run's wall time was not recorded", stats)
	}
}

// A merge that errors is named in the result, not reported as a plain success
// (review #7).
func TestAutopilotFinishReportsAFailedMerge(t *testing.T) {
	ctx := context.Background()
	no := false
	f := newAPFix(t, config.AutopilotConfig{AutoMerge: &no}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome %s", res.Outcome)
	}
	cfg := f.eng.snapshotConfig()
	c := cfg.cfg
	yes := true
	c.Autopilot.AutoMerge = &yes
	f.eng.Reload(c, cfg.registry, nil, cfg.blobs, nil)
	// A lock git cannot get past makes the merge itself fail.
	if err := os.WriteFile(filepath.Join(f.workspace, ".git", "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.eng.apFinish(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != DriveComplete || !strings.Contains(res.Why, "merge failed") {
		t.Fatalf("result = %+v; want the failed merge named", res)
	}
}

// The report lists what still needs a person (review #8).
func TestAutopilotReportManualCriteria(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome %s", res.Outcome)
	}
	rep := f.report()
	if len(rep.ManualCriteria) != 1 || rep.ManualCriteria[0].Requirement != "REQ-1" ||
		!strings.Contains(rep.ManualCriteria[0].Text, "to a person") || rep.ManualCriteria[0].ManualReason != "needs a person" {
		t.Fatalf("manual criteria = %+v", rep.ManualCriteria)
	}
}
