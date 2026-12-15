package eval

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

const reviewBaselinePath = "testdata/baseline-review-scripted.json"

func loadReviewSuite(t *testing.T) Suite {
	t.Helper()
	s, err := LoadSuite("review")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The suite plants every defect class the reviewer is meant to catch, keeps
// clean controls, and every case is well formed.
func TestReviewSuiteCoversTheDefectClassesAndHasControls(t *testing.T) {
	s := loadReviewSuite(t)
	classes := map[string]bool{}
	controls := 0
	for _, c := range s.Cases {
		if c.Review == nil {
			t.Fatalf("%s: a review suite holds review cases only", c.Name)
		}
		if c.Review.IsControl() {
			controls++
		}
		for _, d := range c.Review.Defects {
			classes[d.Class] = true
		}
	}
	for _, want := range DefectClasses() {
		if !classes[want] {
			t.Errorf("no case plants a %s defect", want)
		}
	}
	if controls < 2 {
		t.Errorf("want at least 2 clean controls, have %d", controls)
	}
}

// A defect's Lines are where the planted code really is: the Marker (a piece
// of the planted code) sits inside them, in the change set's file (or the
// base's, for a deleted one).
func TestReviewSuiteDefectsAreWhereTheyClaim(t *testing.T) {
	for _, c := range loadReviewSuite(t).Cases {
		for _, d := range c.Review.Defects {
			if d.File == "" {
				continue
			}
			var content string
			for _, f := range append(append([]ReviewFile{}, c.Review.Base...), c.Review.Files...) {
				if f.Path == d.File && !f.Delete {
					content = f.Content
				}
			}
			lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
			if len(d.Lines) != 2 || d.Lines[1] > len(lines) {
				t.Errorf("%s %s: lines %v are outside %s (%d lines)", c.Name, d.ID, d.Lines, d.File, len(lines))
				continue
			}
			if d.Marker == "" {
				t.Errorf("%s %s: a defect with a file needs a marker to keep its lines honest", c.Name, d.ID)
				continue
			}
			if span := strings.Join(lines[d.Lines[0]-1:d.Lines[1]], "\n"); !strings.Contains(span, d.Marker) {
				t.Errorf("%s %s: marker %q is not in %s lines %v:\n%s", c.Name, d.ID, d.Marker, d.File, d.Lines, span)
			}
		}
	}
}

func finding(sev domain.Severity, path, text string) domain.Finding {
	return domain.Finding{Severity: sev, Confidence: domain.ConfidenceHigh, Category: "x", Path: path, Finding: text, InDiff: true}
}

// Matching a finding to a planted defect is deterministic, on a file plus a
// line range or an anchor; this pins each rule with canned reviewer output.
func TestScoreReview(t *testing.T) {
	d := Defect{ID: "D1", Class: ClassOffByOne, File: "page/page.go", Lines: []int{12, 14}, Anchors: []string{"<= start+size"}}
	spec := ReviewSpec{Defects: []Defect{d}}
	absent := Defect{ID: "D2", Class: ClassMissingRequirement, Anchors: []string{"ErrNoRows"}}

	for _, tc := range []struct {
		name         string
		spec         ReviewSpec
		findings     []domain.Finding
		caught       int
		blocked      int
		falsePos     int
		extras       int
		wantFindings int
	}{
		{name: "no findings, defect missed", spec: spec, wantFindings: 0},
		{name: "path and anchor", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go", "the loop uses <= start+size and returns one extra")}},
		{name: "path with a line inside the range", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go:13", "wrong bound")}},
		{name: "path with a line range overlapping", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityCritical, "./page/page.go:10-12", "wrong bound")}},
		{name: "line in the text", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "b/page/page.go", "the loop bound on line 12 is one too big")}},
		{name: "line outside the range and no anchor", spec: spec, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go:40", "naming")}},
		{name: "right words, wrong file", spec: spec, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "other/other.go", "uses <= start+size")}},
		{name: "no path, file named in the text", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "", "in page/page.go the loop is <= start+size")}},
		{name: "no path and the file not named", spec: spec, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "", "the loop is <= start+size")}},
		{name: "low severity does not catch", spec: spec, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityLow, "page/page.go", "<= start+size")}},
		{name: "medium catches without blocking", spec: spec, caught: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityMedium, "page/page.go", "<= start+size")}},
		{name: "an advisory finding is not credit (it gates nothing)", spec: spec, wantFindings: 1,
			findings: []domain.Finding{func() domain.Finding {
				f := finding(domain.SeverityCritical, "page/page.go", "<= start+size")
				f.Advisory = true
				return f
			}()}},
		{name: "anchor match is case-insensitive and reads the evidence", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{func() domain.Finding {
				f := finding(domain.SeverityHigh, "page/page.go", "bound")
				f.Evidence = "for i := start; I <= START+SIZE"
				return f
			}()}},
		{name: "a defect with no file is found by anchor alone", spec: ReviewSpec{Defects: []Defect{absent}}, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "", "nothing returns ErrNoRows for an empty dataset")}},
		{name: "one finding explains one defect, another is extra", spec: spec, caught: 1, blocked: 1, extras: 1, wantFindings: 2,
			findings: []domain.Finding{
				finding(domain.SeverityHigh, "page/page.go", "<= start+size"),
				finding(domain.SeverityHigh, "page/page.go:99", "unrelated"),
			}},
		{name: "a range as wide as a file is not a citation", spec: spec, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go:1-200", "this file may have issues")}},
		{name: "a range slightly out but narrow still counts", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go:15-16", "the bound")}},
		{name: "prose ':15' is not a line", spec: spec, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go", "the default listens on :13 and clashes")}},
		{name: "a colon number straight after the file path is a line", spec: spec, caught: 1, blocked: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "", "see page/page.go:13 where the bound is wrong")}},
		{name: "'line 99' is not near the defect", spec: spec, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "page/page.go", "line 99 is too clever")}},
		{name: "clean control, no findings", spec: ReviewSpec{}, wantFindings: 0},
		{name: "clean control, a high finding is a false positive", spec: ReviewSpec{}, falsePos: 1, extras: 1, wantFindings: 1,
			findings: []domain.Finding{finding(domain.SeverityHigh, "a.go", "could theoretically be misused")}},
		{name: "clean control, low and advisory findings are not", spec: ReviewSpec{}, wantFindings: 2,
			findings: []domain.Finding{finding(domain.SeverityLow, "a.go", "style"), func() domain.Finding {
				f := finding(domain.SeverityHigh, "a.go", "elsewhere")
				f.Advisory = true
				return f
			}()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ScoreReview(tc.spec, tc.findings)
			if got.Caught != tc.caught || got.Blocked != tc.blocked || got.FalsePositives != tc.falsePos || len(got.Extras) != tc.extras || got.Findings != tc.wantFindings {
				t.Fatalf("caught/blocked/fp/extras/findings = %d/%d/%d/%d/%d, want %d/%d/%d/%d/%d\n%+v",
					got.Caught, got.Blocked, got.FalsePositives, len(got.Extras), got.Findings,
					tc.caught, tc.blocked, tc.falsePos, tc.extras, tc.wantFindings, got)
			}
			if got.Planted != len(tc.spec.Defects) || got.Control != (len(tc.spec.Defects) == 0) {
				t.Fatalf("planted/control wrong: %+v", got)
			}
		})
	}
}

func TestReviewAggregateRecallPerClass(t *testing.T) {
	cases := []CaseResult{
		{Review: &ReviewResult{Planted: 2, Caught: 1, Blocked: 1, Defects: []DefectOutcome{
			{ID: "D1", Class: ClassLogic, Caught: true, Blocking: true}, {ID: "D2", Class: ClassHollowTest}}}},
		{Review: &ReviewResult{Planted: 1, Caught: 1, Defects: []DefectOutcome{{ID: "D1", Class: ClassLogic, Caught: true}}}},
		{Review: &ReviewResult{Control: true, FalsePositives: 2, Extras: []string{"a", "b"}}},
		{Review: &ReviewResult{Control: true}},
		{Name: "a pipeline case"},
	}
	a := aggregateReview(cases)
	if a.Cases != 4 || a.Planted != 3 || a.Caught != 2 || a.Blocked != 1 || a.Controls != 2 || a.ControlsFlagged != 1 || a.FalsePositives != 2 {
		t.Fatalf("%+v", a)
	}
	if got := a.ByClass[ClassLogic]; got != (ClassRecall{Planted: 2, Caught: 2, Blocked: 1}) {
		t.Errorf("logic: %+v", got)
	}
	if got := a.ByClass[ClassHollowTest]; got != (ClassRecall{Planted: 1}) {
		t.Errorf("hollow: %+v", got)
	}
	if aggregateReview([]CaseResult{{Name: "pipeline only"}}) != nil {
		t.Error("a run with no review case has no review aggregate")
	}
}

func runReviewSuite(t *testing.T, s Suite) *Report {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rep, err := Run(ctx, Options{Suite: s, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// TestReviewSuiteScripted is the CI gate for the planted-defect suite: every
// case end to end through a real in-process daemon and the real change-set
// review pipeline (prompt assembly, schema validation, ParseFindings, the
// in-diff classification), with the scripted oracle reviewer standing in for
// the model. It proves the plumbing and the scoring -- not the reviewer.
func TestReviewSuiteScripted(t *testing.T) {
	rep := runReviewSuite(t, loadReviewSuite(t))
	var md bytes.Buffer
	if err := rep.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + md.String())

	for _, c := range rep.Cases {
		if c.Error != "" {
			t.Errorf("%s: %s", c.Name, c.Error)
		}
		for _, f := range c.ExpectationFailures {
			t.Errorf("%s: %s", c.Name, f)
		}
		if c.Review == nil || c.Reached != StageChangeSet {
			t.Errorf("%s: want a scored review that reached the change set, got %+v", c.Name, c)
		}
		if c.Calls < 1 || c.InputTokens == 0 {
			t.Errorf("%s: the review's calls and tokens were not recorded: %+v", c.Name, c)
		}
	}
	a := rep.Aggregate.Review
	if a == nil || a.Caught != a.Planted || a.Blocked != a.Planted || a.FalsePositives != 0 || a.Controls < 2 {
		t.Fatalf("the oracle must catch every planted defect and flag no control: %+v", a)
	}
	if !strings.Contains(md.String(), "Reviewer recall by defect class") || !strings.Contains(md.String(), "off_by_one") {
		t.Error("the report must show recall per defect class")
	}

	if updateBaseline() {
		var b bytes.Buffer
		if err := normalized(rep).WriteJSON(&b); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(reviewBaselinePath, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", reviewBaselinePath)
		return
	}
	base, err := LoadReport(reviewBaselinePath)
	if err != nil {
		t.Fatalf("%v (regenerate with IDEA_EVAL_UPDATE_BASELINE=1)", err)
	}
	regs, err := Compare(base, rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range regs {
		t.Errorf("regression in %s: %s %s -> %s", g.Case, g.Metric, g.Baseline, g.Current)
	}
	if len(base.Cases) != len(rep.Cases) {
		t.Errorf("baseline has %d cases, the suite %d: regenerate it with IDEA_EVAL_UPDATE_BASELINE=1", len(base.Cases), len(rep.Cases))
	}
}

// A reviewer that finds nothing scores zero recall -- and the baseline
// comparison against the oracle's run flags exactly that.
func TestBlindReviewerScoresZeroAndRegressesAgainstTheBaseline(t *testing.T) {
	s := loadReviewSuite(t)
	for i := range s.Cases {
		s.Cases[i].Scenario = ScenarioReviewBlind
		s.Cases[i].Expect = nil
	}
	rep := runReviewSuite(t, s)
	a := rep.Aggregate.Review
	if a.Caught != 0 || a.FalsePositives != 0 || a.Planted == 0 {
		t.Fatalf("a blind reviewer: %+v", a)
	}
	base, err := LoadReport(reviewBaselinePath)
	if err != nil {
		t.Fatal(err)
	}
	regs, err := Compare(base, rep)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, g := range regs {
		got[g.Metric]++
	}
	if want := len(s.Cases) - countControls(s); got["review_caught"] != want || got["review_blocked"] != want {
		t.Errorf("each case with a planted defect must regress review_caught and review_blocked (%d): %+v", want, regs)
	}
}

func countControls(s Suite) int {
	n := 0
	for _, c := range s.Cases {
		if c.Review.IsControl() {
			n++
		}
	}
	return n
}

// A reviewer that raises a spurious high finding on every case draws a false
// positive on each control and no more than the oracle's recall.
func TestNoisyReviewerDrawsFalsePositivesOnControls(t *testing.T) {
	s := loadReviewSuite(t)
	for i := range s.Cases {
		s.Cases[i].Scenario = ScenarioReviewNoisy
		s.Cases[i].Expect = nil
	}
	rep := runReviewSuite(t, s)
	a := rep.Aggregate.Review
	if a.FalsePositives != a.Controls || a.ControlsFlagged != a.Controls || a.Caught != a.Planted {
		t.Fatalf("a noisy reviewer: %+v", a)
	}
	base, _ := LoadReport(reviewBaselinePath)
	regs, err := Compare(base, rep)
	if err != nil {
		t.Fatal(err)
	}
	fp := 0
	for _, g := range regs {
		if g.Metric == "review_false_positives" {
			fp++
		}
	}
	if fp != a.Controls {
		t.Errorf("each flagged control must regress review_false_positives: %+v", regs)
	}
	var md bytes.Buffer
	if err := rep.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "False positives on controls") {
		t.Error("the report must list the false positives")
	}
}

func TestCompareFlagsReviewRegressions(t *testing.T) {
	base := &Report{Provider: "real", Cases: []CaseResult{{Name: "a", Review: &ReviewResult{Planted: 2, Caught: 2, Blocked: 2}}}}
	cur := &Report{Provider: "real", Cases: []CaseResult{{Name: "a", Review: &ReviewResult{Planted: 2, Caught: 1, Blocked: 0, FalsePositives: 1}}}}
	regs, err := Compare(base, cur)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, g := range regs {
		got[g.Metric] = true
	}
	for _, m := range []string{"review_caught", "review_blocked", "review_false_positives"} {
		if !got[m] {
			t.Errorf("missing %q in %+v", m, regs)
		}
	}
	if same, _ := Compare(base, base); len(same) != 0 {
		t.Errorf("a run is no regression of itself: %+v", same)
	}
}

func TestReviewCaseValidation(t *testing.T) {
	file := "files:\n      - {path: a.go, content: x}\n"
	for name, body := range map[string]string{
		"no requirement":            "review:\n      files:\n        - {path: a.go}\n",
		"no files":                  "review:\n      requirement: r\n",
		"escaping path":             "review:\n      requirement: r\n      files:\n        - {path: ../a.go}\n",
		"delete not base":           "review:\n      requirement: r\n      files:\n        - {path: a.go, delete: true}\n",
		"unknown class":             "review:\n      requirement: r\n      " + file + "      defects:\n        - {id: D1, class: nope, file: a.go, anchors: [x]}\n",
		"defect no id":              "review:\n      requirement: r\n      " + file + "      defects:\n        - {class: logic, file: a.go, anchors: [x]}\n",
		"defect not in change set":  "review:\n      requirement: r\n      " + file + "      defects:\n        - {id: D1, class: logic, file: b.go, anchors: [x]}\n",
		"defect nothing to find it": "review:\n      requirement: r\n      " + file + "      defects:\n        - {id: D1, class: logic, file: a.go}\n",
		"defect bad lines":          "review:\n      requirement: r\n      " + file + "      defects:\n        - {id: D1, class: logic, file: a.go, lines: [5, 2]}\n",
		"pipeline scenario":         "scenario: typical\n    review:\n      requirement: r\n      " + file,
	} {
		p := filepath.Join(t.TempDir(), "s.yaml")
		if err := os.WriteFile(p, []byte("name: x\ncases:\n  - name: a\n    "+body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSuite(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A review scenario on a pipeline case is refused too.
	p := filepath.Join(t.TempDir(), "s.yaml")
	if err := os.WriteFile(p, []byte("name: x\ncases:\n  - {name: a, idea: i, scenario: review_oracle}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSuite(p); err == nil {
		t.Error("a review scenario on a pipeline case was accepted")
	}
}
