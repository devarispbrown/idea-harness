package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// TestAutopilotResumesAfterRestart: a daemon that stops while an autopilot run
// is going does not fail the initiative or leave it stalled. The next start
// journals the run as paused, puts the initiative back where it was resting,
// and starts a new driver.
func TestAutopilotResumesAfterRestart(t *testing.T) {
	ctx := context.Background()
	stateRoot := filepath.Join(t.TempDir(), "state")
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// First daemon: a driver is mid-step (the initiative is claimed) when it stops.
	rt1, err := NewRuntime(stateRoot, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	projectID, err := rt1.CreateProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	// CreateProject writes the default config; autopilot is switched on after.
	if err := os.WriteFile(filepath.Join(dir, ".idea-harness", "harness.yaml"), []byte("autopilot:\n  enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pr1, err := rt1.EnsureProject(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := pr1.db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	if err := pr1.db.SetInitiativeStatus(ctx, ini.ID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	if err := pr1.db.ClaimInitiativeRunning(ctx, ini.ID, domain.InitiativePlanApproved); err != nil {
		t.Fatal(err)
	}
	oldOp, err := pr1.db.CreateOperation(ctx, projectID, ini.ID, autopilotOperation)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt1.Close(); err != nil {
		t.Fatal(err)
	}

	// Second daemon: reconciling the project is what runs on first use.
	rt2, err := NewRuntime(stateRoot, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt2.Close() })
	pr2, err := rt2.EnsureProject(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}

	op, err := pr2.db.GetOperation(ctx, oldOp)
	if err != nil || op.Status != domain.OperationFailed {
		t.Fatalf("the interrupted operation = %+v, %v; want it closed", op, err)
	}
	ops, err := pr2.db.ListOperationsByInitiative(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	var drivers int
	for _, o := range ops {
		if o.Type == autopilotOperation && o.ID != oldOp {
			drivers++
		}
	}
	if drivers != 1 {
		t.Fatalf("%d new autopilot drivers were started, want 1", drivers)
	}
	var paused int
	if err := pr2.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = 'autopilot.paused' AND aggregate_id = ?`, ini.ID).Scan(&paused); err != nil || paused != 1 {
		t.Fatalf("paused events = %d, %v; want the pause journaled", paused, err)
	}

	// The new driver ends (there is nothing to build in this project), and the
	// initiative was never failed by the restart.
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := pr2.db.GetInitiative(ctx, ini.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == domain.InitiativeFailed {
			t.Fatalf("the restart failed the initiative: %q", got.FailureReason)
		}
		ops, _ := pr2.db.ListOperationsByInitiative(ctx, ini.ID)
		running := false
		for _, o := range ops {
			if o.Type == autopilotOperation && (o.Status == domain.OperationRunning || o.Status == domain.OperationPending) {
				running = true
			}
		}
		if !running && got.Status != domain.InitiativeRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the resumed driver never ended; initiative %s, operations %+v", got.Status, ops)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestAutopilotOffDoesNotStartADriver: with autopilot off nothing is started,
// and a restarted operation of the same type is failed like any other.
func TestAutopilotOffDoesNotStartADriver(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, iniID := newTestProjectInitiative(t, rt, ts, token)
	pr, err := rt.EnsureProject(t.Context(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	if id := rt.startAutopilot(pr, projectID, iniID); id != "" {
		t.Fatalf("started a driver (%s) with autopilot off", id)
	}
	ops, _ := pr.db.ListOperationsByInitiative(t.Context(), iniID)
	for _, o := range ops {
		if strings.HasPrefix(o.Type, "autopilot") {
			t.Fatalf("an autopilot operation exists: %+v", o)
		}
	}
}
