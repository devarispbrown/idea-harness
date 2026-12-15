package eval

import "fmt"

// Regression is one way a run is worse than its baseline.
type Regression struct {
	Case     string `json:"case"`
	Metric   string `json:"metric"`
	Baseline string `json:"baseline"`
	Current  string `json:"current"`
}

// CheckBaseline says, before a run starts, whether a run of suite (against
// model, "" for the scripted provider) could be compared with base: the
// baseline must be the same kind of run and share at least one case with the
// suite. Compare enforces the same after the fact; this is for refusing a
// paid run that could never be compared.
func CheckBaseline(base *Report, suite Suite, model string) error {
	provider := "scripted"
	if model != "" {
		provider = "real"
	}
	if base.Provider != provider {
		return fmt.Errorf("the baseline is a %s run and this will be a %s run; compare like with like", base.Provider, provider)
	}
	have := make(map[string]bool, len(base.Cases))
	for _, c := range base.Cases {
		have[c.Name] = true
	}
	for _, c := range suite.Cases {
		if have[c.Name] {
			return nil
		}
	}
	return fmt.Errorf("the baseline has none of this run's %d case(s) (it has %d); there is nothing to compare", len(suite.Cases), len(base.Cases))
}

// CostRegressionRatio is how much more a case may cost than its baseline
// before it counts as a regression. Real-model spend varies run to run, so
// only a clear jump is flagged; a scripted run costs nothing either way.
const CostRegressionRatio = 1.25

// Compare returns every way cur is worse than base, case by case (matched by
// name; a case only one side has is skipped, so a filtered run can still be
// compared). Only outcomes are compared -- how far a case got, whether each
// review converged and in how many cycles, how many times a human was needed,
// whether verification passed, whether it errored -- plus, for a planted-defect
// case, defects caught, defects that would block approval and false positives
// on a control, and cost when both runs were billed. Wall time is reported but never compared: it measures the
// machine and the provider's queue as much as the harness.
//
// Comparing a scripted run with a real one is refused: neither predicts the
// other, and a "regression" between them would be noise.
func Compare(base, cur *Report) ([]Regression, error) {
	if base.Provider != cur.Provider {
		return nil, fmt.Errorf("eval: the baseline is a %s run and this is a %s run; compare like with like", base.Provider, cur.Provider)
	}
	byName := make(map[string]CaseResult, len(base.Cases))
	for _, c := range base.Cases {
		byName[c.Name] = c
	}
	// A comparison that matches no case compares nothing, and an empty
	// regression list would read as a pass: say so instead (a suite renamed, a
	// wrong baseline file, a --case filter that excludes everything saved).
	matched := false
	for _, c := range cur.Cases {
		if _, ok := byName[c.Name]; ok {
			matched = true
			break
		}
	}
	if len(cur.Cases) > 0 && !matched {
		return nil, fmt.Errorf("eval: the baseline has none of this run's cases (it has %d, this run has %d); there is nothing to compare", len(base.Cases), len(cur.Cases))
	}
	var out []Regression
	add := func(c, metric string, b, n any) {
		out = append(out, Regression{Case: c, Metric: metric, Baseline: fmt.Sprint(b), Current: fmt.Sprint(n)})
	}
	for _, c := range cur.Cases {
		b, ok := byName[c.Name]
		if !ok {
			continue
		}
		if stageRank(c.Reached) < stageRank(b.Reached) {
			add(c.Name, "reached", b.Reached, c.Reached)
		}
		if b.PRDConverged && !c.PRDConverged {
			add(c.Name, "prd_converged", true, false)
		}
		if c.PRDCycles > b.PRDCycles {
			add(c.Name, "prd_cycles", b.PRDCycles, c.PRDCycles)
		}
		if b.PlanConverged && !c.PlanConverged {
			add(c.Name, "plan_converged", true, false)
		}
		if len(c.HumanStops) > len(b.HumanStops) {
			add(c.Name, "human_stops", len(b.HumanStops), len(c.HumanStops))
		}
		if b.VerifyPassed && !c.VerifyPassed {
			add(c.Name, "verify_passed", true, false)
		}
		if b.Error == "" && c.Error != "" {
			add(c.Name, "error", "none", c.Error)
		}
		if b.Review != nil && c.Review != nil {
			if c.Review.Caught < b.Review.Caught {
				add(c.Name, "review_caught", b.Review.Caught, c.Review.Caught)
			}
			if c.Review.Blocked < b.Review.Blocked {
				add(c.Name, "review_blocked", b.Review.Blocked, c.Review.Blocked)
			}
			if !c.Review.Control && len(c.Review.Extras) > len(b.Review.Extras) {
				add(c.Name, "review_unexplained", len(b.Review.Extras), len(c.Review.Extras))
			}
			if c.Review.FalsePositives > b.Review.FalsePositives {
				add(c.Name, "review_false_positives", b.Review.FalsePositives, c.Review.FalsePositives)
			}
		}
		if b.CostUSD > 0 && c.CostUSD > b.CostUSD*CostRegressionRatio {
			add(c.Name, "cost_usd", fmt.Sprintf("%.4f", b.CostUSD), fmt.Sprintf("%.4f", c.CostUSD))
		}
	}
	return out, nil
}
