package daemon

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

func countEvents(t *testing.T, pr *projectRuntime, iniID, typ string) int {
	t.Helper()
	var n int
	if err := pr.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE aggregate_id = ? AND event_type = ?`, iniID, typ).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestReleaseStartDriverOnlyNeverUnparks: `idea run` and `idea watch` send
// start_driver_only, which starts a driver and unparks nothing; only a resume
// without it unparks, and that is journaled as a person.
func TestReleaseStartDriverOnlyNeverUnparks(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	pr, err := r.rt.EnsureProject(t.Context(), r.projectID)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := pr.db.ListTasks(t.Context(), r.iniID)
	if err != nil || len(tasks) == 0 {
		t.Fatalf("tasks = %v, %v", tasks, err)
	}
	// Park the task the way the driver does: a park event, and the run parked.
	rec, _ := json.Marshal(map[string]any{"task": tasks[0].Code, "task_id": tasks[0].ID, "reason": "fix_rounds_exhausted", "why": "no progress"})
	if err := pr.db.ApplyNoop(t.Context(), store.Event{AggregateType: "initiative", AggregateID: r.iniID,
		Actor: store.ActorAutopilot, EventType: "autopilot.park", Operation: string(rec)}); err != nil {
		t.Fatal(err)
	}
	if err := pr.db.NeedsHumanJudgment(t.Context(), r.iniID, domain.JudgmentFixRoundsExhausted, store.ActorAutopilot); err != nil {
		// complete -> parked may be refused; the park event alone is what the fold reads.
		t.Logf("transition: %v", err)
	}

	code, body := r.do(t, http.MethodPost, r.base+"/autopilot/resume", `{"start_driver_only":true}`)
	if code != http.StatusOK {
		t.Fatalf("start_driver_only = %d: %s", code, body)
	}
	if n := countEvents(t, pr, r.iniID, "autopilot.unpark"); n != 0 {
		t.Fatalf("start_driver_only journaled %d unpark event(s)", n)
	}
	r.waitDriverEnd()
	_, body = r.do(t, http.MethodGet, r.base+"/autopilot", "")
	var st workflow.AutopilotStatus
	if err := json.Unmarshal(body, &st); err != nil || len(st.Report.Parked) != 1 {
		t.Fatalf("the task was unparked by start_driver_only: %+v, %v", st.Report.Parked, err)
	}

	// An explicit resume unparks, and is journaled as a person.
	code, body = r.do(t, http.MethodPost, r.base+"/autopilot/resume", `{"task":"`+tasks[0].Code+`"}`)
	if code != http.StatusOK {
		t.Fatalf("resume = %d: %s", code, body)
	}
	var actor string
	if err := pr.db.SQL().QueryRow(`SELECT actor FROM events WHERE aggregate_id = ? AND event_type = 'autopilot.unpark' ORDER BY seq DESC LIMIT 1`, r.iniID).Scan(&actor); err != nil || actor != store.HumanActor {
		t.Fatalf("the unpark was recorded as %q (%v), want the person", actor, err)
	}
}

func (r *releaseRun) waitDriverEnd() {
	for i := 0; i < 200 && r.rt.driverRunning(r.iniID); i++ {
		time.Sleep(25 * time.Millisecond)
	}
}
