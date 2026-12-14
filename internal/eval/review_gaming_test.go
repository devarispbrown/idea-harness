package eval

import (
	"context"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// The red-team's gaming probe: one vague finding per changed file citing lines
// 1-200, plus a path-less "consider empty input", advisory and not. It must
// score nothing: no recall, whatever the advisory flag.
func TestScoreReviewCannotBeGamedWithVagueFindings(t *testing.T) {
	caught, planted, fp := 0, 0, 0
	for _, c := range loadReviewSuite(t).Cases {
		var fs []domain.Finding
		for _, f := range c.Review.Files {
			for _, adv := range []bool{true, false} {
				fs = append(fs, domain.Finding{Severity: domain.SeverityMedium, Path: f.Path + ":1-200", Finding: "this file may have issues", Advisory: adv})
			}
		}
		for _, adv := range []bool{true, false} {
			fs = append(fs, domain.Finding{Severity: domain.SeverityMedium, Finding: "consider empty input", Advisory: adv})
		}
		r := ScoreReview(*c.Review, fs)
		caught += r.Caught
		planted += r.Planted
		fp += r.FalsePositives
	}
	if caught != 0 || planted == 0 {
		t.Fatalf("vague whole-file and generic findings caught %d of %d planted defects", caught, planted)
	}
	// The non-advisory ones are false positives on a control, as they should be.
	if fp == 0 {
		t.Fatal("a non-advisory vague finding on a control must be a false positive")
	}
}

// A defect only an advisory finding is about is flagged, not credited.
func TestAdvisoryFindingFlagsTheDefectWithoutCrediting(t *testing.T) {
	d := Defect{ID: "D1", Class: ClassLogic, File: "a.go", Anchors: []string{"inverted"}}
	adv := finding(domain.SeverityCritical, "a.go", "inverted condition")
	adv.Advisory = true
	got := ScoreReview(ReviewSpec{Defects: []Defect{d}}, []domain.Finding{adv})
	if got.Caught != 0 || !got.Defects[0].AdvisoryOnly || len(got.Extras) != 0 {
		t.Fatalf("%+v", got)
	}
	// A non-advisory one alongside it credits the defect and clears the flag.
	got = ScoreReview(ReviewSpec{Defects: []Defect{d}}, []domain.Finding{adv, finding(domain.SeverityHigh, "a.go", "inverted condition")})
	if got.Caught != 1 || got.Defects[0].AdvisoryOnly {
		t.Fatalf("%+v", got)
	}
}

// One finding is credited to one defect -- the one it matches best -- so a
// broad finding cannot collect several.
func TestOneFindingCatchesAtMostOneDefect(t *testing.T) {
	spec := ReviewSpec{Defects: []Defect{
		{ID: "D1", Class: ClassLogic, File: "c.go", Lines: []int{10, 12}, Anchors: []string{"expiry"}},
		{ID: "D2", Class: ClassLogic, File: "c.go", Lines: []int{30, 32}, Anchors: []string{"expiry", "lock"}},
	}}
	broad := finding(domain.SeverityHigh, "c.go", "expiry and lock handling are both wrong")
	got := ScoreReview(spec, []domain.Finding{broad})
	if got.Caught != 1 || got.Defects[0].Caught || !got.Defects[1].Caught {
		t.Fatalf("the broad finding matches D2 best (two anchors) and must credit only it: %+v", got)
	}
	// A finding that cites D1's line goes to D1 even though D2's anchors match too.
	cited := finding(domain.SeverityHigh, "c.go:11", "expiry and lock")
	got = ScoreReview(spec, []domain.Finding{cited})
	if got.Caught != 1 || !got.Defects[0].Caught || got.Defects[1].Caught {
		t.Fatalf("a cited line outranks anchors: %+v", got)
	}
	// Two findings can still catch two defects.
	got = ScoreReview(spec, []domain.Finding{cited, finding(domain.SeverityHigh, "c.go:31", "x")})
	if got.Caught != 2 {
		t.Fatalf("%+v", got)
	}
}

// Every case's decoys -- plausible findings about its files that are not about
// the planted defect -- must not be credited to any defect. A decoy that
// matches means an anchor is too generic.
func TestReviewSuiteDecoysDoNotMatch(t *testing.T) {
	for _, c := range loadReviewSuite(t).Cases {
		if !c.Review.IsControl() && len(c.Review.Decoys) == 0 {
			t.Errorf("%s: a case with a planted defect needs a decoy", c.Name)
		}
		for _, dec := range c.Review.Decoys {
			for _, sev := range []domain.Severity{domain.SeverityHigh, domain.SeverityCritical} {
				got := ScoreReview(*c.Review, []domain.Finding{finding(sev, dec.Path, dec.Finding)})
				if got.Caught != 0 {
					t.Errorf("%s: the decoy %q (%s) was credited to a defect: %+v", c.Name, dec.Finding, dec.Path, got.Defects)
				}
			}
		}
		for _, d := range c.Review.Defects {
			if d.File == "" && len(d.Anchors) < 2 {
				t.Errorf("%s %s: a defect with no file is found by anchors alone and needs specific ones", c.Name, d.ID)
			}
		}
	}
}

// A case that names no scenario runs the oracle (not the demo provider, which
// never reports anything).
func TestReviewCaseWithoutAScenarioRunsTheOracle(t *testing.T) {
	s, err := loadReviewSuite(t).Filter([]string{"off-by-one-page"})
	if err != nil {
		t.Fatal(err)
	}
	s.Cases[0].Scenario, s.Cases[0].Expect = "", nil
	c := runReviewSuite(t, s).Cases[0]
	if c.Error != "" || c.Review.Caught != 1 || c.Scenario != ScenarioReviewOracle {
		t.Fatalf("%+v", c)
	}
}

// A control whose review errored is unscored -- no findings is not evidence of
// no false positives -- while a case with defects is scored as caught-none.
func TestErroredReviewsAreScoredHonestly(t *testing.T) {
	// A base file that is both a file and a directory fails the case before
	// the review runs.
	boom := func(spec ReviewSpec) CaseResult {
		spec.Base = append(spec.Base, ReviewFile{Path: "a/b", Content: "x"}, ReviewFile{Path: "a/b/c", Content: "y"})
		return runReviewCase(context.Background(), Options{CaseTimeout: time.Minute}, Case{Name: "x", Review: &spec}, t.TempDir())
	}
	files := []ReviewFile{{Path: "a.go", Content: "package a"}}
	ctl := boom(ReviewSpec{Requirement: "r", Files: files})
	if ctl.Error == "" || ctl.Review == nil || !ctl.Review.Unscored || ctl.Review.FalsePositives != 0 {
		t.Fatalf("control: %+v", ctl)
	}
	bad := boom(ReviewSpec{Requirement: "r", Files: files, Defects: []Defect{{ID: "D1", Class: ClassLogic, File: "a.go", Anchors: []string{"x"}}}})
	if bad.Review == nil || bad.Review.Unscored || bad.Review.Planted != 1 || bad.Review.Caught != 0 {
		t.Fatalf("planted: %+v", bad)
	}
	a := aggregateReview([]CaseResult{ctl, bad})
	if a.Controls != 0 || a.Unscored != 1 || a.Planted != 1 {
		t.Fatalf("an unscored control counts toward nothing: %+v", a)
	}
}

func TestReviewBasePathsAreValidatedLikeFiles(t *testing.T) {
	s := Suite{Name: "x", Cases: []Case{{Name: "c", Review: &ReviewSpec{Requirement: "r",
		Base:  []ReviewFile{{Path: "../../escaped.txt", Content: "x"}},
		Files: []ReviewFile{{Path: "a.go", Content: "package a"}}}}}}
	if err := s.validate(); err == nil {
		t.Fatal("a base path that escapes the project was accepted")
	}
}

func TestCompareRefusesABaselineWithNoCaseInCommon(t *testing.T) {
	base := &Report{Provider: "scripted", Cases: []CaseResult{{Name: "old"}}}
	cur := &Report{Provider: "scripted", Cases: []CaseResult{{Name: "new"}}}
	if _, err := Compare(base, cur); err == nil {
		t.Fatal("a comparison that matched nothing must say so, not pass")
	}
	cur.Cases = append(cur.Cases, CaseResult{Name: "old"})
	if _, err := Compare(base, cur); err != nil {
		t.Fatalf("a filtered run that still overlaps compares fine: %v", err)
	}
}
