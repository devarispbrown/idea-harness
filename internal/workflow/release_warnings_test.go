package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The dirty-checkout warning was only in the daemon log although
// docs/configuration.md says the harness "lists" it. It is in the run report.
func TestRunReportListsTheDirtyCheckoutWarning(t *testing.T) {
	ctx := context.Background()
	eng, _, iniID, _ := autopilotFixture(t, autopilotOn())

	// A clean checkout: nothing to warn about.
	if _, err := eng.EnsureAutopilotWorkspace(ctx, iniID); err != nil {
		t.Fatal(err)
	}
	rep, err := eng.AutopilotReport(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Warnings == nil || len(rep.Warnings) != 0 {
		t.Fatalf("clean checkout warnings = %#v, want an empty list", rep.Warnings)
	}

	// A dirty one, in a second project.
	eng2, _, iniID2, workspace2 := autopilotFixture(t, autopilotOn())
	if err := os.WriteFile(filepath.Join(workspace2, "scratch.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := eng2.EnsureAutopilotWorkspace(ctx, iniID2); err != nil {
		t.Fatal(err)
	}
	rep, err = eng2.AutopilotReport(ctx, iniID2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "scratch.txt") || !strings.Contains(rep.Warnings[0], "uncommitted") {
		t.Fatalf("warnings = %#v, want the dirty-checkout warning naming scratch.txt", rep.Warnings)
	}
}
