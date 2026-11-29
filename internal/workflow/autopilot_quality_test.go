package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// Real run 12: a repo over 200 files calibrates to thorough rigor, which gates
// the core quality dimensions; autopilot never measured them, so every
// requirement verified and the run still parked "on verification" with an
// empty inbox. Autopilot now measures a gated dimension before the gate, and
// a park the gate still causes names what is unmet.
func TestAutopilotMeasuresGatedQualityBeforeTheGate(t *testing.T) {
	f := newAPFix(t, config.AutopilotConfig{}, []string{"A"}, nil)
	f.eng.cfgMu.Lock()
	f.eng.cfg.Verify.Dimensions = map[string]string{"docs_completeness": "gate"}
	f.eng.cfgMu.Unlock()
	res := f.drive()
	sc, err := f.eng.QualityScorecard(context.Background(), f.iniID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range sc.GateUnmet {
		if strings.Contains(g, "not measured") {
			t.Fatalf("gated dimension never measured: %v (outcome %s: %s)", sc.GateUnmet, res.Outcome, res.Why)
		}
	}
	if res.Outcome != DriveComplete && !strings.Contains(res.Why, "quality: ") {
		t.Fatalf("outcome %s, why %q: a park on the gate must name what is unmet", res.Outcome, res.Why)
	}
}
