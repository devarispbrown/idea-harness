package daemon

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// A person's Stop records "Stopped by you"; a daemon shutdown, which cancels
// every operation too, records that the daemon shut down (red-team review of
// the Stop wording).
func TestCancelReasonTellsStopFromShutdown(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, _ := newTestProjectInitiative(t, rt, ts, token)
	pr, err := rt.EnsureProject(t.Context(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		byYou bool
		want  string
	}{{true, StoppedByYouReason}, {false, StoppedByShutdownReason}} {
		ini := createBareInitiative(t, pr)
		opID, err := pr.db.CreateOperation(t.Context(), projectID, ini, "advance_initiative")
		if err != nil {
			t.Fatal(err)
		}
		if tc.byYou {
			rt.cancelMu.Lock()
			if rt.stoppedByYou == nil {
				rt.stoppedByYou = map[string]bool{}
			}
			rt.stoppedByYou[opID] = true
			rt.cancelMu.Unlock()
		}
		rt.failOperation(opID, ini, "test", cancelled, pr, context.Canceled, true)
		got, err := pr.db.GetInitiative(t.Context(), ini)
		if err != nil {
			t.Fatal(err)
		}
		if got.FailureReason != tc.want {
			t.Errorf("byYou=%v: reason %q, want %q", tc.byYou, got.FailureReason, tc.want)
		}
	}
}

func createBareInitiative(t *testing.T, pr *projectRuntime) string {
	t.Helper()
	ini := &domain.Initiative{Title: "t", Description: "d", Status: domain.InitiativeRunning}
	if err := pr.db.CreateInitiative(t.Context(), ini); err != nil {
		t.Fatal(err)
	}
	return ini.ID
}
