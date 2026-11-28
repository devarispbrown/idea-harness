package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestAcceptanceCriterionVerifyRoundTrip: a criterion stored before the verify
// fields existed (requirements.acceptance_criteria_json, no migration) still
// decodes, reads as "not machine-checkable", and re-encodes byte-for-byte, so
// rewriting an old requirement does not look like a changed criterion.
func TestAcceptanceCriterionVerifyRoundTrip(t *testing.T) {
	const old = `[{"metric":"latency","target":"200ms","condition":"p95"}]`
	var acs []AcceptanceCriterion
	if err := json.Unmarshal([]byte(old), &acs); err != nil {
		t.Fatal(err)
	}
	if len(acs) != 1 || acs[0].Verify != "" || acs[0].VerifyKind != "" || acs[0].ManualReason != "" {
		t.Fatalf("legacy row decoded with verify fields set: %+v", acs)
	}
	if acs[0].MachineCheckable() || acs[0].DeclaredManual() {
		t.Fatalf("a legacy criterion is neither machine-checkable nor declared manual: %+v", acs[0])
	}
	out, err := json.Marshal(acs)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != old {
		t.Fatalf("legacy criterion re-encoded as %s, want %s", out, old)
	}

	withVerify := []AcceptanceCriterion{
		{Metric: "m", Target: "1", Condition: "c", Verify: "go test ./x", VerifyKind: VerifyCommand},
		{Metric: "m", Target: "1", Condition: "c", VerifyKind: VerifyManual, ManualReason: "needs a browser"},
	}
	b, err := json.Marshal(withVerify)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"verify":"go test ./x"`) || !strings.Contains(string(b), `"verify_kind":"manual"`) {
		t.Fatalf("verify fields not encoded: %s", b)
	}
	var back []AcceptanceCriterion
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back[0] != withVerify[0] || back[1] != withVerify[1] {
		t.Fatalf("round trip changed the criteria: %+v", back)
	}
	if !back[0].MachineCheckable() || back[1].MachineCheckable() || !back[1].DeclaredManual() {
		t.Fatalf("MachineCheckable/DeclaredManual wrong: %+v", back)
	}
}

func TestVerifyKindValid(t *testing.T) {
	if !VerifyCommand.Valid() || !VerifyManual.Valid() || VerifyKind("browser").Valid() {
		t.Fatal("VerifyKind.Valid disagrees with its two values")
	}
}
