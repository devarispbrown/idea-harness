package daemon

import (
	"net/http"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestReleaseRefusedWhileADriverRuns: approve and discard answer 409 while a
// driver is working on the initiative; once it ends they work.
func TestReleaseRefusedWhileADriverRuns(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	r.rt.driversMu.Lock()
	if r.rt.drivers == nil {
		r.rt.drivers = map[string]bool{}
	}
	r.rt.drivers[r.iniID] = true
	r.rt.driversMu.Unlock()
	for _, path := range []string{"/release/approve", "/release/discard"} {
		code, body := r.do(t, http.MethodPost, r.base+path, "")
		if code != http.StatusConflict || !strings.Contains(string(body), "still working") {
			t.Fatalf("POST %s with a driver running = %d: %s", path, code, body)
		}
	}
	r.rt.driversMu.Lock()
	delete(r.rt.drivers, r.iniID)
	r.rt.driversMu.Unlock()
	if code, body := r.do(t, http.MethodPost, r.base+"/release/approve", ""); code != http.StatusOK {
		t.Fatalf("approve after the driver ended = %d: %s", code, body)
	}
}

// TestReleaseDiscardNeedsAFinalState: discard of a run that has not ended is 409.
func TestReleaseDiscardNeedsAFinalState(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	pr, err := r.rt.EnsureProject(t.Context(), r.projectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := pr.db.SetInitiativeStatus(t.Context(), r.iniID, domain.InitiativePlanApproved, "orchestrator"); err != nil {
		t.Fatal(err)
	}
	code, body := r.do(t, http.MethodPost, r.base+"/release/discard", "")
	if code != http.StatusConflict || !strings.Contains(string(body), "has not finished") {
		t.Fatalf("discard of an unfinished run = %d: %s", code, body)
	}
}

// TestReleaseApprovePRRefusesAMergedBranch: a pull request for what is already
// merged is a 409 that says so.
func TestReleaseApprovePRRefusesAMergedBranch(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	if code, body := r.do(t, http.MethodPost, r.base+"/release/approve", `{"pr":false}`); code != http.StatusOK {
		t.Fatalf("approve = %d: %s", code, body)
	}
	code, body := r.do(t, http.MethodPost, r.base+"/release/approve", `{"pr":true}`)
	if code != http.StatusConflict || !strings.Contains(string(body), "already merged") {
		t.Fatalf("approve --pr of a merged branch = %d: %s", code, body)
	}
}

