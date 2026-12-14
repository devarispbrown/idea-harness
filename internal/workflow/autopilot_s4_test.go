package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// journaled returns the autopilot events of one type, oldest first.
func (f *apFix) journaled(eventType string) []apRecord {
	f.t.Helper()
	entries, err := f.eng.apJournal(context.Background(), f.iniID)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []apRecord
	for _, en := range entries {
		if en.Type == eventType {
			out = append(out, en.Rec)
		}
	}
	return out
}

// TestAutopilotNotify is AC-18 on the engine's side: each of the five events
// is journaled once, with the report in one line and the inbox count, and a
// repeat with nothing in between is not journaled twice.
func TestAutopilotNotify(t *testing.T) {
	ctx := context.Background()

	t.Run("ready_for_review carries the summary and the inbox count", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A"}, nil)
		res := f.drive()
		if res.Outcome != DriveComplete {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		got := f.journaled(apEvReady)
		if len(got) != 1 {
			t.Fatalf("%d ready_for_review events, want 1", len(got))
		}
		// The release waits for approval (release_gate) and the one criterion
		// needs a person: two things in the inbox.
		if got[0].Inbox != 2 {
			t.Errorf("inbox = %d, want 2 (the manual criterion and the release)", got[0].Inbox)
		}
		for _, want := range []string{"DEMO", "0 of 1 requirements verified", "1 need you", "1 commit(s)", "not merged", "release_gate"} {
			if !strings.Contains(got[0].Summary, want) {
				t.Errorf("summary %q lacks %q", got[0].Summary, want)
			}
		}
		if len(f.journaled(apEvComplete)) != 1 || len(f.journaled(apEvMergeSkip)) == 0 {
			t.Errorf("complete %d, merge_skipped %d", len(f.journaled(apEvComplete)), len(f.journaled(apEvMergeSkip)))
		}
	})

	t.Run("a merged run says so, and merged is journaled with the sha", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		if res := f.drive(); res.Outcome != DriveComplete {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		merged := f.journaled(apEvMerged)
		if len(merged) != 1 || merged[0].MergeSHA == "" {
			t.Fatalf("merged events = %+v", merged)
		}
		ready := f.journaled(apEvReady)
		if len(ready) != 1 || !strings.Contains(ready[0].Summary, "merged into main") {
			t.Fatalf("ready_for_review = %+v", ready)
		}
	})

	t.Run("a parked task escalates once", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		f.tests = func(string, int) bool { return false }
		res := f.drive()
		if res.Outcome != DriveParked {
			t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
		}
		esc := f.journaled(apEvEscalated)
		if len(esc) != 1 {
			t.Fatalf("%d escalated events, want 1 (the run ending is not a second one): %+v", len(esc), esc)
		}
		if esc[0].Task != "TASK-1" || esc[0].Reason != domain.JudgmentFixRoundsExhausted || esc[0].Inbox != 1 {
			// the parked task (the criterion has no evidence yet)
			t.Errorf("escalated = %+v, want TASK-1, fix_rounds_exhausted, inbox 1", esc[0])
		}
		if len(f.journaled(apEvCapHit)) != 0 || len(f.journaled(apEvReady)) != 0 {
			t.Error("a parked run also sent cap_hit or ready_for_review")
		}
	})

	t.Run("a cap sends cap_hit", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerRelease: 1}, []string{"A", "B"}, nil)
		res := f.drive()
		if res.Outcome != DriveParked || res.Reason != domain.JudgmentCapHit {
			t.Fatalf("outcome = %s reason %s (%s)", res.Outcome, res.Reason, res.Why)
		}
		hit := f.journaled(apEvCapHit)
		if len(hit) != 1 || !strings.Contains(hit[0].Why, "max_rounds_per_release") || hit[0].Summary == "" {
			t.Fatalf("cap_hit = %+v", hit)
		}
		if len(f.journaled(apEvEscalated)) != 0 {
			t.Error("a cap also sent escalated")
		}
	})

	t.Run("a daemon restart sends paused with the summary", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		f.eng.MarkAutopilotPaused(ctx, f.iniID, "the daemon restarted; the run continues")
		got := f.journaled(apEvPaused)
		if len(got) != 1 || got[0].Summary == "" {
			t.Fatalf("paused = %+v", got)
		}
		if st, _ := f.eng.apState(ctx, f.iniID); !st.Paused {
			t.Fatal("the run is not folded as paused")
		}
	})

	t.Run("the watchdog fires once after 15 minutes of nothing", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		now := time.Now()
		w := f.eng.NewWatchdog(f.iniID, now)
		if fired, err := w.Check(ctx, now, DefaultNoProgressAfter); err != nil || fired {
			t.Fatalf("fired right after the last event: %v, %v", fired, err)
		}
		later := now.Add(DefaultNoProgressAfter + time.Minute)
		fired, err := w.Check(ctx, later, DefaultNoProgressAfter)
		if err != nil || !fired {
			t.Fatalf("the watchdog did not fire: %v, %v", fired, err)
		}
		if fired, _ := w.Check(ctx, later.Add(time.Minute), DefaultNoProgressAfter); fired {
			t.Fatal("the watchdog fired twice for the same stall")
		}
		got := f.journaled(apEvNoProgress)
		if len(got) != 1 || !strings.Contains(got[0].Why, "minutes") || got[0].Summary == "" {
			t.Fatalf("no_progress = %+v", got)
		}
		// A state change re-arms it.
		f.eng.apAppend(ctx, f.iniID, apEvRound, apRecord{Task: "TASK-1", TaskID: f.tasks["A"].ID, Round: 1})
		if fired, _ := w.Check(ctx, time.Now().Add(2*DefaultNoProgressAfter), DefaultNoProgressAfter); !fired {
			t.Fatal("the watchdog did not re-arm after a state change")
		}
	})

	t.Run("a running agent or check is progress, however quiet the log is", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		now := time.Now()
		w := f.eng.NewWatchdog(f.iniID, now)
		// A step holds the claim (the agent is working, or a check is running).
		if err := f.db.ClaimInitiativeRunning(ctx, f.iniID, domain.InitiativePlanApproved); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 4; i++ {
			at := now.Add(time.Duration(i) * DefaultNoProgressAfter)
			if fired, err := w.Check(ctx, at, DefaultNoProgressAfter); err != nil || fired {
				t.Fatalf("the watchdog fired at +%d x 15 min over a running step: %v, %v", i, fired, err)
			}
		}
		if len(f.journaled(apEvNoProgress)) != 0 {
			t.Fatal("no_progress was journaled over a running step")
		}
		// Once the step is over and the log stays quiet, it does fire.
		if err := f.db.ReleaseInitiativeClaim(ctx, f.iniID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
			t.Fatal(err)
		}
		// The release itself is an event, stamped with the real clock.
		if fired, _ := w.Check(ctx, time.Now().Add(time.Minute), DefaultNoProgressAfter); fired {
			t.Fatal("the watchdog fired the minute after a step ended")
		}
		if fired, _ := w.Check(ctx, time.Now().Add(DefaultNoProgressAfter+2*time.Minute), DefaultNoProgressAfter); !fired {
			t.Fatal("the watchdog never fired after the step ended")
		}
	})

	t.Run("the watchdog reads only what is new", func(t *testing.T) {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		w := f.eng.NewWatchdog(f.iniID, time.Now())
		if _, err := w.Check(ctx, time.Now(), DefaultNoProgressAfter); err != nil {
			t.Fatal(err)
		}
		first := w.since
		if first == 0 {
			t.Fatal("the cursor did not move past the existing events")
		}
		f.eng.apAppend(ctx, f.iniID, apEvStarted, apRecord{})
		if _, err := w.Check(ctx, time.Now(), DefaultNoProgressAfter); err != nil {
			t.Fatal(err)
		}
		if w.since <= first {
			t.Fatalf("the cursor stayed at %d after a new event", first)
		}
	})
}

// TestAutopilotStatus: the status read, task by task, from the journal.
func TestAutopilotStatus(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A", "B"}, map[string][]string{"B": {"A"}})

	st, err := f.eng.AutopilotStatus(ctx, f.iniID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.State != "running" || !st.DriverRunning || len(st.Tasks) != 2 {
		t.Fatalf("before the run: %+v", st)
	}
	if st.Tasks[0].Code != "TASK-1" || st.Tasks[0].Wave != 0 || st.Tasks[1].Code != "TASK-2" || st.Tasks[1].Wave != 1 {
		t.Fatalf("waves = %+v", st.Tasks)
	}
	for _, tk := range st.Tasks {
		if tk.Status != "waiting" || tk.MaxRounds != 3 {
			t.Fatalf("task = %+v", tk)
		}
	}
	// With no driver, an initiative at rest is waiting.
	if st, _ := f.eng.AutopilotStatus(ctx, f.iniID, false); st.State != "waiting" {
		t.Fatalf("state with no driver = %s", st.State)
	}

	f.tests = func(title string, n int) bool { return !(title == "A" && n == 1) }
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
	st, err = f.eng.AutopilotStatus(ctx, f.iniID, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "complete" || !strings.Contains(st.Why, "release_gate") || st.Merge == nil || st.Merge.Merged {
		t.Fatalf("after the run: state %s, why %q, merge %+v", st.State, st.Why, st.Merge)
	}
	if st.Branch != "idea/csv-export" || st.StartBranch != "main" {
		t.Fatalf("branch %q, start %q", st.Branch, st.StartBranch)
	}
	for _, tk := range st.Tasks {
		if tk.Status != "applied" || tk.ChangeSet == "" {
			t.Fatalf("task = %+v", tk)
		}
	}
	if st.Tasks[0].Round != 2 {
		t.Fatalf("TASK-1 rounds = %d, want 2 (one failed, one passed)", st.Tasks[0].Round)
	}
	if st.Report == nil || len(st.Report.Commits) != 2 || !st.Report.Demo || !st.Report.CommitsUnsigned {
		t.Fatalf("report = %+v", st.Report)
	}
	// Approving the release merges it, and the status says so.
	out, err := f.eng.ApproveRelease(ctx, f.iniID, false)
	if err != nil || !out.Merged || out.MergeSHA == "" {
		t.Fatalf("ApproveRelease = %+v, %v", out, err)
	}
	st, _ = f.eng.AutopilotStatus(ctx, f.iniID, false)
	if st.State != "merged" || st.Merge == nil || !st.Merge.Merged || st.Merge.MergeSHA != out.MergeSHA {
		t.Fatalf("after approval: state %s, merge %+v", st.State, st.Merge)
	}
	// Approving again is not an error and not a second merge.
	again, err := f.eng.ApproveRelease(ctx, f.iniID, false)
	if err != nil || !again.Merged {
		t.Fatalf("second approval = %+v, %v", again, err)
	}
	if again.MergeSHA != out.MergeSHA {
		t.Fatalf("second approval merge_sha = %q, want the recorded %q", again.MergeSHA, out.MergeSHA)
	}
}

// TestAutopilotStatusOff: with autopilot off the same read works, with `off`.
func TestAutopilotStatusOff(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	f.eng.cfg.Autopilot.Enabled = false
	st, err := f.eng.AutopilotStatus(ctx, f.iniID, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.State != "off" || len(st.Tasks) != 1 || st.Tasks[0].Status != "waiting" {
		t.Fatalf("status = %+v", st)
	}
	if _, err := f.eng.ApproveRelease(ctx, f.iniID, false); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("ApproveRelease with no release = %v, want ErrNoRelease", err)
	}
	if err := f.eng.ResumeAutopilot(ctx, f.iniID, ""); !errors.Is(err, ErrAutopilotOff) {
		t.Fatalf("ResumeAutopilot with autopilot off = %v", err)
	}
}

// TestAutopilotReportCriteria: per requirement what was proved, with the
// command and the exit code, and what still needs a person.
func TestAutopilotReportCriteria(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"unused"}, nil)
	ini := &domain.Initiative{Title: "Recipe app", Description: "A recipe sharing app"}
	if err := f.db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	if status, err := f.eng.Run(ctx, ini.ID, ini.Description); err != nil || status != domain.InitiativeApproved {
		t.Fatalf("Run = %s, %v", status, err)
	}
	if res, err := f.eng.DriveAutopilot(ctx, ini.ID); err != nil || res.Outcome != DriveComplete {
		t.Fatalf("DriveAutopilot = %+v, %v", res, err)
	}
	rep, err := f.eng.AutopilotReport(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	var pass, needs *ReportCriterion
	for i := range rep.Requirements {
		for j := range rep.Requirements[i].Criteria {
			c := &rep.Requirements[i].Criteria[j]
			switch c.Status {
			case "pass":
				pass = c
			case "needs_you":
				needs = c
			}
		}
	}
	if pass == nil || pass.Command == "" || pass.ExitCode == nil || *pass.ExitCode != 0 {
		t.Fatalf("no machine pass with a command and exit 0: %+v", rep.Requirements)
	}
	if needs == nil || needs.Command != "" || needs.ManualReason == "" || needs.ExitCode != nil {
		t.Fatalf("no manual criterion with a reason: %+v", rep.Requirements)
	}
	if rep.Requirements[0].Status != "needs_you" {
		t.Fatalf("requirement status = %s, want needs_you", rep.Requirements[0].Status)
	}
	if !rep.Demo || !rep.CommitsUnsigned {
		t.Fatalf("demo %v, unsigned %v", rep.Demo, rep.CommitsUnsigned)
	}
	if d := rep.Hotspots.TestCountDelta; d == nil || *d != 0 || rep.TestCountDelta == nil || *rep.TestCountDelta != 0 {
		t.Fatalf("test count delta = %v / %v, want 0 (the demo change adds no tests)", d, rep.TestCountDelta)
	}
	if rep.Hotspots.Suppression == nil || rep.Hotspots.Tamper == nil || rep.Hotspots.ProtectedPaths == nil {
		t.Fatal("hotspot lists must be empty arrays, not null")
	}
	b, _ := json.Marshal(rep)
	for _, key := range []string{`"requirements"`, `"hotspots"`, `"merge"`, `"inbox_count"`, `"demo":true`, `"commits_unsigned":true`, `"summary"`, `"branch"`, `"start_branch"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("the report JSON lacks %s", key)
		}
	}
}

// TestAutopilotInbox: every kind of open item, with the actions that resolve it.
func TestAutopilotInbox(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A", "B"}, nil)
	f.tests = func(title string, n int) bool { return title != "A" }
	dec := &domain.Decision{InitiativeID: f.iniID, Code: "DEC-1", Type: "product", Question: "Which format?",
		Options: []string{"csv", "tsv"}, Recommendation: "whichever the finance team already uses", Status: domain.DecisionOpen}
	if err := f.db.CreateDecision(ctx, dec); err != nil {
		t.Fatal(err)
	}
	q := &domain.Question{InitiativeID: f.iniID, Question: "Who reads it?", Status: domain.QuestionOpen}
	if err := f.db.CreateQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	if res := f.drive(); res.Outcome != DriveParked {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
	if got := decisionByID(t, f, dec.ID); got.Status != domain.DecisionOpen {
		t.Fatalf("a recommendation that names no option was resolved: %+v", got)
	}

	items, err := f.eng.Inbox(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]InboxItem{}
	for _, it := range items {
		byID[it.ID] = it
		if it.InitiativeID != f.iniID || it.Title == "" || it.CreatedAt.IsZero() || len(it.Actions) == 0 {
			t.Errorf("incomplete item %+v", it)
		}
		for _, a := range it.Actions {
			if a.Method != "POST" || !strings.HasPrefix(a.Path, "/") {
				t.Errorf("%s: action %+v", it.ID, a)
			}
		}
	}
	d := byID[f.iniID+":decision:DEC-1"]
	if d.Kind != "decision" || len(d.Actions) != 2 || d.Actions[0].Body["resolution"] != "csv" ||
		d.Actions[0].Path != "/decisions/"+dec.ID+"/resolve" || !strings.Contains(d.Detail, "whichever the finance team") {
		t.Errorf("decision item = %+v", d)
	}
	qi := byID[f.iniID+":question:"+q.ID]
	if qi.Kind != "question" || qi.Actions[0].Body["answer"] != AnswerPlaceholder || qi.Actions[0].Path != "/questions/"+q.ID+"/answer" {
		t.Errorf("question item = %+v", qi)
	}
	p := byID[f.iniID+":parked:TASK-1"]
	if p.Kind != "parked_task" || p.Reason != string(domain.JudgmentFixRoundsExhausted) || !strings.HasSuffix(p.Actions[0].Path, "/autopilot/resume") ||
		p.Actions[0].Body["task"] != "TASK-1" {
		t.Errorf("parked item = %+v", p)
	}
	if byID[f.iniID+":parked:TASK-2"].ID != "" {
		t.Error("TASK-2 was not parked (it passes), but it is in the inbox")
	}
	m := byID[f.iniID+":manual:REQ-1#0"]
	if m.Kind != "manual_criterion" || len(m.Actions) != 2 || m.Actions[0].Body["requirement"] != "REQ-1" || m.Actions[0].Body["pass"] != true {
		t.Errorf("manual item = %+v", m)
	}
	// The run is parked, so there is no release item yet.
	if byID[f.iniID+":release"].ID != "" {
		t.Error("a release item for a run that has not finished")
	}

	// The whole project's inbox is the same list.
	all, err := f.eng.Inbox(ctx, "")
	if err != nil || len(all) != len(items) {
		t.Fatalf("project inbox = %d items, %v; want %d", len(all), err, len(items))
	}
	// An item list is oldest first.
	for i := 1; i < len(all); i++ {
		if all[i].CreatedAt.Before(all[i-1].CreatedAt) {
			t.Fatal("the inbox is not oldest first")
		}
	}
}

// TestAutopilotInboxRelease: a finished release that waits for approval is an
// inbox item with approve, pull request and discard; once merged it is gone.
func TestAutopilotInboxRelease(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	items, err := f.eng.Inbox(ctx, f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	var rel *InboxItem
	for i := range items {
		if items[i].Kind == "release" {
			rel = &items[i]
		}
	}
	if rel == nil || rel.ID != f.iniID+":release" || len(rel.Actions) != 2 ||
		rel.Actions[0].Body["pr"] != false || rel.Actions[1].Body["pr"] != true {
		t.Fatalf("release item = %+v", rel)
	}
	// /next names the wait rather than `done` (UX pass 2026-12: a script
	// looping on /next stopped with the branch unmerged).
	if a, _ := f.eng.NextAction(ctx, f.iniID); a != "release" {
		t.Fatalf("next with the release waiting = %q, want release", a)
	}
	if _, err := f.eng.ApproveRelease(ctx, f.iniID, false); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.eng.NextAction(ctx, f.iniID); a != "done" {
		t.Fatalf("next after the merge = %q, want done", a)
	}
	items, _ = f.eng.Inbox(ctx, f.iniID)
	for _, it := range items {
		if it.Kind == "release" {
			t.Fatalf("the release is merged but still in the inbox: %+v", it)
		}
	}
}

// TestAutopilotInboxAutoMergeSkipped: the merge was skipped (here a conflict
// with the user's checkout), so the release waits even with release_gate off.
func TestAutopilotInboxAutoMergeSkipped(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	// An untracked file in the checkout that the release also adds: git refuses
	// the merge rather than overwrite it.
	if err := os.WriteFile(filepath.Join(f.workspace, "hello.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	rep := f.report()
	if rep.Merge == nil || rep.Merge.Merged || rep.Merge.SkippedReason == "" {
		t.Fatalf("merge = %+v, want a skipped merge with a reason", rep.Merge)
	}
	items, _ := f.eng.Inbox(ctx, f.iniID)
	found := false
	for _, it := range items {
		found = found || (it.Kind == "release" && strings.Contains(it.Detail, "skipped"))
	}
	if !found {
		t.Fatalf("no release item after a skipped merge: %+v", items)
	}
	// The user's file is untouched.
	if b, _ := os.ReadFile(filepath.Join(f.workspace, "hello.txt")); string(b) != "mine" {
		t.Fatal("the user's file was changed")
	}
}

// TestAutopilotResumeParked: resuming gives a parked task one more round, not
// the whole cap, and puts the run back to work.
func TestAutopilotResumeParked(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerRelease: 10}, []string{"A"}, nil)
	f.tests = func(string, int) bool { return false }
	if res := f.drive(); res.Outcome != DriveParked {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
	ran := f.attempts["A"]
	ini, _ := f.db.GetInitiative(ctx, f.iniID)
	if ini.Status != domain.InitiativeNeedsHumanJudgment {
		t.Fatalf("status = %s", ini.Status)
	}
	if err := f.eng.ResumeAutopilot(ctx, f.iniID, "TASK-9"); !errors.Is(err, ErrNotResumable) {
		t.Fatalf("resuming a task that is not parked = %v", err)
	}
	if err := f.eng.ResumeAutopilot(ctx, f.iniID, ""); err != nil {
		t.Fatal(err)
	}
	ini, _ = f.db.GetInitiative(ctx, f.iniID)
	if ini.Status != domain.InitiativePlanApproved {
		t.Fatalf("after resume the initiative is %s, want plan_approved", ini.Status)
	}
	st, err := f.eng.AutopilotStatus(ctx, f.iniID, true)
	if err != nil || st.Tasks[0].Status != "waiting" || st.Tasks[0].MaxRounds != 1 {
		t.Fatalf("task after resume = %+v, %v", st.Tasks, err)
	}
	// It fails again: exactly one more round, then parked again with the new limit.
	res := f.drive()
	if res.Outcome != DriveParked {
		t.Fatalf("outcome after resume = %s (%s)", res.Outcome, res.Why)
	}
	if got := f.attempts["A"]; got != ran+1 {
		t.Fatalf("the agent ran %d more times, want exactly 1", got-ran)
	}
	if rep := f.report(); len(rep.Parked) != 1 || !strings.Contains(rep.Parked[0].Why, "1 of 1 rounds") {
		t.Fatalf("parked = %+v", rep.Parked)
	}
	// Fixed now: resume once more and it completes.
	f.tests = nil
	if err := f.eng.ResumeAutopilot(ctx, f.iniID, "TASK-1"); err != nil {
		t.Fatal(err)
	}
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Why)
	}
}

// TestAutopilotResumeRefusals: a run parked on the PRD or plan review, or on
// the dollar budget, is not something resuming clears.
func TestAutopilotResumeRefusals(t *testing.T) {
	ctx := context.Background()
	for _, reason := range []domain.JudgmentReason{domain.JudgmentPlanReview, domain.JudgmentBudget} {
		f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
		if _, err := f.eng.apParkRun(ctx, f.iniID, reason, "because"); err != nil {
			t.Fatal(err)
		}
		if err := f.eng.ResumeAutopilot(ctx, f.iniID, ""); !errors.Is(err, ErrNotResumable) {
			t.Errorf("%s: ResumeAutopilot = %v, want ErrNotResumable", reason, err)
		}
	}
}

// TestAutopilotDiscardRelease: discard removes the worktree and the branch of a
// merged release, and refuses an unmerged one and says why.
func TestAutopilotDiscardRelease(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	err := f.eng.DiscardRelease(ctx, f.iniID)
	if !errors.Is(err, git.ErrReleaseNotMerged) || !strings.Contains(err.Error(), "idea release approve") {
		t.Fatalf("DiscardRelease of an unmerged release = %v", err)
	}
	if !git.BranchExists(ctx, f.workspace, "idea/csv-export") {
		t.Fatal("a refused discard deleted the branch")
	}
	if _, err := f.eng.ApproveRelease(ctx, f.iniID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.eng.DiscardRelease(ctx, f.iniID); err != nil {
		t.Fatalf("DiscardRelease after the merge: %v", err)
	}
	if git.BranchExists(ctx, f.workspace, "idea/csv-export") {
		t.Fatal("the branch is still there")
	}
	if _, err := os.Stat(filepath.Join(f.workspace, ".idea", "worktrees", "csv-export")); !os.IsNotExist(err) {
		t.Fatal("the worktree is still there")
	}
	// The merged work is in main.
	if _, err := os.Stat(filepath.Join(f.workspace, "hello.txt")); err != nil {
		t.Fatalf("the merged work is gone: %v", err)
	}
	if err := f.eng.DiscardRelease(ctx, f.iniID); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("a second discard = %v, want ErrNoRelease", err)
	}
}
