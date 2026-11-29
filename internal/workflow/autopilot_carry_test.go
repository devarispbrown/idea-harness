package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

// Real-model run 6: round 2 fixed what round 1 was sent back for, round 3
// started from the workspace again and lost it, and its brief named only round
// 2's finding. Under autopilot a fix round starts from the previous attempt's
// files and the brief lists every earlier round's findings.
func TestAutopilotFixRoundBuildsOnThePreviousAttempt(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{MaxRoundsPerTask: 3}, []string{"Implement core"}, nil)
	seen := map[int]string{} // round -> content of keep.txt the agent found
	f.agent = func(_ string, n int, workRoot string) {
		b, _ := os.ReadFile(filepath.Join(workRoot, "keep.txt"))
		seen[n] = string(b)
		if n == 1 {
			_ = os.WriteFile(filepath.Join(workRoot, "keep.txt"), []byte("fixed in round 1"), 0o644)
		}
	}
	// Different findings each round, so no round is "no progress".
	f.fp.EnqueueResponse("change_set_review", blockingReview("verify_hollow", "the multibyte case is not tested"))
	f.fp.EnqueueResponse("change_set_review", blockingReview("verify_hollow", "the exact signature is not asserted"))
	res := f.drive()
	if res.Outcome != DriveComplete {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	if seen[1] != "" {
		t.Fatalf("round 1 started with keep.txt = %q; it starts from the workspace", seen[1])
	}
	for _, n := range []int{2, 3} {
		if seen[n] != "fixed in round 1" {
			t.Fatalf("round %d started without round 1's fix (keep.txt = %q)", n, seen[n])
		}
	}
	briefs := f.briefs["Implement core"]
	if len(briefs) != 3 {
		t.Fatalf("%d briefs, want 3", len(briefs))
	}
	if strings.Contains(briefs[0], "already contains your previous attempt") {
		t.Fatal("round 1's brief claims a previous attempt")
	}
	if !strings.Contains(briefs[1], "already contains your previous attempt (CHG-1)") {
		t.Fatalf("round 2's brief does not say where it starts:\n%s", briefs[1])
	}
	third := briefs[2]
	for _, want := range []string{"Earlier rounds of this task were also sent back", "the multibyte case is not tested", "the exact signature is not asserted"} {
		if !strings.Contains(third, want) {
			t.Fatalf("round 3's brief lacks %q:\n%s", want, third)
		}
	}
	// The applied change set is the whole change against the workspace, and
	// says it continued.
	sets := f.csFor("Implement core")
	last := sets[len(sets)-1]
	if last.Status != domain.ChangeSetApplied {
		t.Fatalf("last change set %s is %s", last.HumanID, last.Status)
	}
	if b, err := os.ReadFile(filepath.Join(f.workspace, "keep.txt")); err != nil || string(b) != "fixed in round 1" {
		t.Fatalf("the release lost round 1's fix: %q, %v", b, err)
	}
	fs, _ := f.db.ListFindingsByTarget(t.Context(), "change_set", last.ID)
	carried := false
	for _, x := range fs {
		carried = carried || (x.Category == "carried_over" && strings.Contains(x.Finding, "previous attempt"))
	}
	if !carried {
		t.Fatal("the change set does not say it continued from the previous attempt")
	}
}

// Without autopilot a rejected change set is a person's call: the next run
// starts from the workspace, as before.
func TestNoCarryWithoutAutopilot(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
	f.eng.cfg.Autopilot.Enabled = false
	if _, ok := f.eng.priorAttemptToCarry(t.Context(), []domain.ChangeSet{{ID: "x", HumanID: "CHG-1", Status: domain.ChangeSetRejected, PatchDigest: "d"}}); ok {
		t.Fatal("carried a change set with autopilot off")
	}
}

// A change set with a hard stop on it (a credential, a path escape) is never
// the starting point of another round, even one a person gave after it parked.
func TestNoCarryAfterAHardStop(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
	f.tests = func(_ string, n int) bool { return n >= 2 }
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	var rejected domain.ChangeSet
	for _, cs := range f.csFor("Implement core") {
		if cs.Status == domain.ChangeSetRejected {
			rejected = cs
		}
	}
	if rejected.ID == "" {
		t.Fatal("no rejected change set")
	}
	if _, ok := f.eng.priorAttemptToCarry(t.Context(), []domain.ChangeSet{rejected}); !ok {
		t.Fatal("test premise: a sent-back change set is carried")
	}
	hard := domain.Finding{InitiativeID: f.iniID, TargetType: "change_set", TargetID: rejected.ID,
		Severity: domain.SeverityCritical, Confidence: domain.ConfidenceHigh, Category: "deny",
		Code: domain.DenyCodePathEscape, Finding: "path escape"}
	if err := f.db.CreateFinding(t.Context(), &hard); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.eng.priorAttemptToCarry(t.Context(), []domain.ChangeSet{rejected}); ok {
		t.Fatal("a change set with a hard stop was carried into the next round")
	}
}

// Only a change set autopilot sent back is carried, and only its findings are
// reasons in later briefs; a person's ruling is not overridden.
func TestCarryOnlyWhatAutopilotSentBack(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"Implement core"}, nil)
	f.fp.EnqueueResponse("change_set_review", blockingReview("correctness", "the export drops the last row"))
	if res := f.drive(); res.Outcome != DriveComplete {
		t.Fatalf("outcome %s (%s)", res.Outcome, res.Why)
	}
	var rejected, applied domain.ChangeSet
	for _, cs := range f.csFor("Implement core") {
		switch cs.Status {
		case domain.ChangeSetRejected:
			rejected = cs
		case domain.ChangeSetApplied:
			applied = cs
		}
	}
	ctx := t.Context()
	if _, ok := f.eng.priorAttemptToCarry(ctx, []domain.ChangeSet{rejected}); !ok {
		t.Fatal("test premise: autopilot's send-back is carried")
	}
	if s := f.eng.earlierRoundsSection(ctx, []domain.ChangeSet{rejected, applied}, applied); !strings.Contains(s, "the export drops the last row") {
		t.Fatalf("test premise: the earlier finding is listed: %q", s)
	}
	// The same change set, its findings ruled on by a person.
	fs, _ := f.db.ListFindingsByTarget(ctx, "change_set", rejected.ID)
	for _, x := range fs {
		if x.Disposition != "" {
			if err := f.db.SetFindingDisposition(ctx, x.ID, domain.DispositionRejected, "human"); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A rejected change set autopilot's journal never sent back is a person's.
	byPerson := rejected
	byPerson.HumanID = "CHG-99"
	if _, ok := f.eng.priorAttemptToCarry(ctx, []domain.ChangeSet{byPerson}); ok {
		t.Fatal("a change set a person rejected was carried")
	}
	if s := f.eng.earlierRoundsSection(ctx, []domain.ChangeSet{rejected, applied}, applied); strings.Contains(s, "the export drops the last row") {
		t.Fatalf("a finding a person dismissed is listed as one to keep fixed: %q", s)
	}
}

// The brief claims only what was carried, and names what was not.
func TestCarryBriefNoteSaysWhatWasCarried(t *testing.T) {
	if carryBriefNote(nil) != "" || carryBriefNote(&carryResult{from: "CHG-1"}) != "" {
		t.Fatal("a note for a carry that wrote nothing")
	}
	if carryBriefNote(&carryResult{carried: []string{"a.go"}}) != "" {
		t.Fatal("a stopped-run partial is not a previous attempt")
	}
	n := carryBriefNote(&carryResult{from: "CHG-2", carried: []string{"a.go"}, skipped: []string{"b.go: base changed"}})
	for _, w := range []string{"previous attempt (CHG-2)", "were not carried", "b.go: base changed"} {
		if !strings.Contains(n, w) {
			t.Fatalf("note lacks %q: %s", w, n)
		}
	}
}
