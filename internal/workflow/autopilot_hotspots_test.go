package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestAutopilotReportHotspots: suppression and tamper findings that are still
// open at the end, and the files that run by themselves, are listed; a finding
// someone accepted is not.
func TestAutopilotReportHotspots(t *testing.T) {
	ctx := context.Background()
	f := newAPFix(t, config.AutopilotConfig{ReleaseGate: true}, []string{"A"}, nil)
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome = %s", res.Outcome)
	}
	cs := f.csFor("A")[0]
	add := func(category, finding, evidence string, disp domain.Disposition) {
		t.Helper()
		fd := &domain.Finding{InitiativeID: f.iniID, TargetType: "change_set", TargetID: cs.ID,
			Severity: domain.SeverityHigh, Confidence: domain.ConfidenceHigh, Category: category,
			Finding: finding, Evidence: evidence, Disposition: disp}
		if err := f.db.CreateFinding(ctx, fd); err != nil {
			t.Fatal(err)
		}
	}
	add("suppression", "adds //nolint to export.go", "export.go:12", "")
	add("suppression", "adds t.Skip to a test", "export_test.go:3", domain.DispositionAcceptedRisk)
	add("acceptance", tamperFindingLead+" (1 item(s)): ...", "export_test.go: TestHeader deleted (verify of REQ-1 criterion 1)", "")
	add("protected_path", "This change set changes 1 file(s) that run automatically", ".github/workflows/ci.yml (a CI workflow, added)", "")

	hs := f.report().Hotspots
	if len(hs.Suppression) != 1 || !strings.Contains(hs.Suppression[0], "nolint") {
		t.Errorf("suppression = %v (the accepted one must not be listed)", hs.Suppression)
	}
	if len(hs.Tamper) != 1 || !strings.Contains(hs.Tamper[0], "TestHeader deleted") {
		t.Errorf("tamper = %v", hs.Tamper)
	}
	if len(hs.ProtectedPaths) != 1 || !strings.Contains(hs.ProtectedPaths[0], ".github/workflows/ci.yml") {
		t.Errorf("protected paths = %v", hs.ProtectedPaths)
	}
}
