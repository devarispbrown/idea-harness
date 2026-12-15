package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
)

// TestReviewFileSetPromptMatchesExecute: the prompt the planted-defect eval's
// reviewer gets is the one a real change set's reviewer gets. Execute reviews
// the placeholder change set the internal executor writes; the same files are
// then put through ReviewFileSet for the same task, and the two reviewer
// system prompts must be identical but for the lines naming the change set
// itself (its id and patch digest).
func TestReviewFileSetPromptMatchesExecute(t *testing.T) {
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled})
	eng.SetWorkRoot(t.TempDir())
	eng.SetWorkspaceRoot(t.TempDir())
	ctx := context.Background()

	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	req := &domain.Requirement{
		InitiativeID: ini.ID, Statement: "Cap retries", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{{Metric: "cap", Target: "30s", Condition: "always", Verify: "go test ./... -run TestCap", VerifyKind: domain.VerifyCommand}},
	}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{InitiativeID: ini.ID, Title: "t", Statement: "s", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, req.ID, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	patch, err := eng.loadPatch(&cs)
	if err != nil || len(patch.Files) == 0 {
		t.Fatalf("patch: %v, %+v", err, patch)
	}
	var files []PlantedFile
	for _, fc := range patch.Files {
		data, err := eng.contentBlobs().Get(fc.Digest)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, PlantedFile{Path: fc.Path, Content: string(data)})
	}
	if _, _, err := eng.ReviewFileSet(ctx, ini.ID, cs.TaskID, files); err != nil {
		t.Fatal(err)
	}
	var systems []string
	for _, c := range fp.Calls() {
		if c.JSONSchemaName == ChangeSetReviewSchemaName {
			systems = append(systems, c.System)
		}
	}
	if len(systems) != 2 {
		t.Fatalf("want the Execute review and the planted one, got %d review calls", len(systems))
	}
	strip := func(s string) string {
		var keep []string
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, "Change set: ") || strings.HasPrefix(l, "Patch digest: ") || strings.HasPrefix(l, "Task: ") {
				continue
			}
			keep = append(keep, l)
		}
		return strings.Join(keep, "\n")
	}
	if a, b := strip(systems[0]), strip(systems[1]); a != b {
		t.Fatalf("the planted-defect reviewer prompt differs from Execute's:\n--- execute ---\n%s\n--- planted ---\n%s", a, b)
	}
}

// ReviewFileSet puts a hand-built change set through the same reviewer
// Execute uses: the reviewer sees each file's content and a deleted file as a
// deletion, is shown the requirement's verify command, and its findings come
// back classified against the change set's files (a finding naming one of
// them is not demoted to advisory).
func TestReviewFileSetRunsTheRealReviewer(t *testing.T) {
	fp := model.NewFakeProvider()
	eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled})
	eng.SetWorkRoot(t.TempDir())
	eng.SetWorkspaceRoot(t.TempDir())
	ctx := context.Background()

	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	req := &domain.Requirement{
		InitiativeID: ini.ID, Statement: "Cap retries", Priority: domain.PriorityMust, Status: domain.RequirementApproved,
		AcceptanceCriteria: []domain.AcceptanceCriterion{{Metric: "cap", Target: "30s", Condition: "always", Verify: "go test ./... -run TestCapMarker", VerifyKind: domain.VerifyCommand}},
	}
	if err := db.CreateRequirement(ctx, req); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{InitiativeID: ini.ID, Title: "t", Statement: "s", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, req.ID, nil); err != nil {
		t.Fatal(err)
	}
	fp.SetResponse(ChangeSetReviewSchemaName, `{"findings":[{"severity":"high","confidence":"high","category":"logic",`+
		`"finding":"cap missing","recommendation":"add it","path":"retry/retry.go","in_diff":false}]}`)

	_, findings, err := eng.ReviewFileSet(ctx, ini.ID, task.ID, []PlantedFile{
		{Path: "retry/retry.go", Content: "package retry\n\nfunc PlantedMarkerBody() {}\n"},
		{Path: "retry/retry_test.go", Delete: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Advisory || findings[0].Path != "retry/retry.go" {
		t.Fatalf("a finding naming a file of the change set must stay blocking even when the reviewer says in_diff:false: %+v", findings)
	}
	var system string
	for _, c := range fp.Calls() {
		if c.JSONSchemaName == ChangeSetReviewSchemaName {
			system = c.System
		}
	}
	for _, want := range []string{"PlantedMarkerBody", "delete retry/retry_test.go", "go test ./... -run TestCapMarker", "verify_hollow"} {
		if !strings.Contains(system, want) {
			t.Errorf("the reviewer was not shown %q", want)
		}
	}
}
