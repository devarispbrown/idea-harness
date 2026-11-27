package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// autopilotProject is a project with autopilot on and one initiative at rest.
func autopilotProject(t *testing.T) (*Runtime, *projectRuntime, string, string) {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(filepath.Join(t.TempDir(), "state"), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	projectID, err := rt.CreateProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".idea-harness", "harness.yaml"), []byte("autopilot:\n  enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.ReloadProject(ctx, projectID); err != nil {
		t.Fatal(err)
	}
	pr, err := rt.EnsureProject(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := pr.db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	if err := pr.db.SetInitiativeStatus(ctx, ini.ID, domain.InitiativePlanApproved, store.ActorOrchestrator); err != nil {
		t.Fatal(err)
	}
	return rt, pr, projectID, ini.ID
}

func driverOps(t *testing.T, pr *projectRuntime, iniID string) int {
	t.Helper()
	ops, err := pr.db.ListOperationsByInitiative(context.Background(), iniID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, o := range ops {
		if o.Type == autopilotOperation {
			n++
		}
	}
	return n
}

// There is exactly one driver per initiative: while one holds the slot, no
// second is started (review #3).
func TestAutopilotOneDriverPerInitiative(t *testing.T) {
	rt, pr, projectID, iniID := autopilotProject(t)
	rt.driversMu.Lock()
	rt.drivers = map[string]bool{iniID: true}
	rt.driversMu.Unlock()
	if id := rt.startAutopilot(pr, projectID, iniID); id != "" || driverOps(t, pr, iniID) != 0 {
		t.Fatalf("a second driver was started (%q)", id)
	}
	rt.driversMu.Lock()
	delete(rt.drivers, iniID)
	rt.driversMu.Unlock()
	if id := rt.startAutopilot(pr, projectID, iniID); id == "" {
		t.Fatal("no driver was started once the slot was free")
	}
}

// When an operation on an autopilot initiative ends and no driver is running,
// one is started (review #1, #3): this is what carries on after a person's
// execute, retry or approve.
func TestAutopilotDriverStartsAfterAnOperation(t *testing.T) {
	ctx := context.Background()
	rt, pr, projectID, iniID := autopilotProject(t)
	opID, err := pr.db.CreateOperation(ctx, projectID, iniID, "execute_initiative")
	if err != nil {
		t.Fatal(err)
	}
	rt.launchOperation(opID, func(context.Context) {
		_ = pr.db.SetOperationStatus(ctx, opID, domain.OperationSucceeded, "")
	})
	deadline := time.Now().Add(10 * time.Second)
	for driverOps(t, pr, iniID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no driver was started after the operation ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Raising a cap that a run is parked on starts it again (review #1): the
// reload that follows a config change calls resumeCapParked.
func TestAutopilotReloadResumesACapParkedRun(t *testing.T) {
	ctx := context.Background()
	rt, pr, projectID, iniID := autopilotProject(t)
	if err := pr.db.NeedsHumanJudgment(ctx, iniID, domain.JudgmentCapHit, store.ActorAutopilot); err != nil {
		t.Fatal(err)
	}
	// The cap still holds nothing back (no rounds, no agent minutes): the run
	// must have been parked at a cap that has since been raised.
	rt.resumeCapParked(pr, projectID)
	deadline := time.Now().Add(10 * time.Second)
	for driverOps(t, pr, iniID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the parked run was not restarted")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got, _ := pr.db.GetInitiative(ctx, iniID); got.Status == domain.InitiativeNeedsHumanJudgment && got.JudgmentReason == domain.JudgmentCapHit {
		t.Fatal("the initiative is still parked on cap_hit")
	}
}
