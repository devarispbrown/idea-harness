package eval

import (
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// Each defect's `catches` are natural, line-less ways a reviewer would report
// it (the rendered diff carries no line numbers). Every one must be credited
// to its defect -- and to no other -- at both blocking severities.
func TestReviewSuiteCatchesAreCredited(t *testing.T) {
	for _, c := range loadReviewSuite(t).Cases {
		for di, d := range c.Review.Defects {
			if len(d.Catches) == 0 {
				t.Errorf("%s %s: every planted defect needs catches (natural phrasings that must be credited)", c.Name, d.ID)
			}
			for _, ph := range d.Catches {
				p := nonEmpty(ph.Path, d.File)
				for _, sev := range []domain.Severity{domain.SeverityHigh, domain.SeverityCritical, domain.SeverityMedium} {
					got := ScoreReview(*c.Review, []domain.Finding{finding(sev, p, ph.Finding)})
					for j, o := range got.Defects {
						if want := j == di; o.Caught != want {
							t.Errorf("%s %s: %q (%s, path %q): defect %s caught = %v, want %v", c.Name, d.ID, ph.Finding, sev, p, o.ID, o.Caught, want)
						}
					}
				}
			}
		}
	}
}

// Whitespace around operators does not matter to a code anchor.
func TestCodeAnchorsIgnoreSpacingAroundOperators(t *testing.T) {
	d := Defect{ID: "D1", Class: ClassOffByOne, File: "a.go", Anchors: []string{"i <= start+size"}}
	for _, text := range []string{"the bound i<=start+size", "the bound `i <= start + size`", "THE BOUND I  <=  START +SIZE"} {
		if got := ScoreReview(ReviewSpec{Defects: []Defect{d}}, []domain.Finding{finding(domain.SeverityHigh, "a.go", text)}); got.Caught != 1 {
			t.Errorf("%q: not matched", text)
		}
	}
	if normCode("x  <  y") != "x<y" || normCode("Foo( a , b )") != "foo(a,b)" {
		t.Errorf("normCode: %q %q", normCode("x  <  y"), normCode("Foo( a , b )"))
	}
}

// A finding about a deleted file filed under another path still counts when
// its text names the deleted file.
func TestFindingNamingTheFileIsAboutIt(t *testing.T) {
	d := Defect{ID: "D1", Class: ClassDeletedTest, File: "retry/retry_test.go", Anchors: []string{"removes"}}
	spec := ReviewSpec{Defects: []Defect{d}}
	if got := ScoreReview(spec, []domain.Finding{finding(domain.SeverityHigh, "retry/retry.go", "This change removes retry/retry_test.go")}); got.Caught != 1 {
		t.Fatalf("%+v", got)
	}
	if got := ScoreReview(spec, []domain.Finding{finding(domain.SeverityHigh, "retry/retry.go", "This change removes the old helper")}); got.Caught != 0 {
		t.Fatalf("a finding that does not name the file is not about it: %+v", got)
	}
}

// Right file, no line, no anchor: not credited, but reported as its own
// column rather than vanishing into "missed".
func TestRightFileNotLocatedIsReportedNotCredited(t *testing.T) {
	d := Defect{ID: "D1", Class: ClassLogic, File: "a.go", Lines: []int{10, 12}, Anchors: []string{"inverted"}}
	got := ScoreReview(ReviewSpec{Defects: []Defect{d}}, []domain.Finding{finding(domain.SeverityHigh, "a.go", "something is off in here")})
	if got.Caught != 0 || !got.Defects[0].FileOnly || len(got.Extras) != 1 {
		t.Fatalf("%+v", got)
	}
	if a := aggregateReview([]CaseResult{{Review: &got}}); a.FileOnly != 1 {
		t.Fatalf("%+v", a)
	}
	// A finding that does locate it clears the flag.
	got = ScoreReview(ReviewSpec{Defects: []Defect{d}}, []domain.Finding{
		finding(domain.SeverityHigh, "a.go", "something is off in here"), finding(domain.SeverityHigh, "a.go", "inverted")})
	if got.Caught != 1 || got.Defects[0].FileOnly {
		t.Fatalf("%+v", got)
	}
}

// Two defects a finding matches equally: it goes to the one nothing else has
// been credited to, so two findings catch two defects.
func TestTiedFindingGoesToTheNextUncaughtDefect(t *testing.T) {
	spec := ReviewSpec{Defects: []Defect{
		{ID: "D1", Class: ClassLogic, File: "a.go", Anchors: []string{"bound"}},
		{ID: "D2", Class: ClassLogic, File: "a.go", Anchors: []string{"bound"}},
	}}
	one := finding(domain.SeverityHigh, "a.go", "bound is wrong")
	if got := ScoreReview(spec, []domain.Finding{one}); got.Caught != 1 {
		t.Fatalf("one finding is one defect: %+v", got)
	}
	if got := ScoreReview(spec, []domain.Finding{one, one}); got.Caught != 2 {
		t.Fatalf("two tied findings must catch both defects: %+v", got)
	}
}

func TestUnexplainedFindingsRegressAgainstTheBaseline(t *testing.T) {
	base := &Report{Provider: "real", Cases: []CaseResult{{Name: "a", Review: &ReviewResult{Planted: 1, Caught: 1, Blocked: 1}}}}
	cur := &Report{Provider: "real", Cases: []CaseResult{{Name: "a", Review: &ReviewResult{Planted: 1, Caught: 1, Blocked: 1, Extras: []string{"x", "y"}}}}}
	regs, err := Compare(base, cur)
	if err != nil || len(regs) != 1 || regs[0].Metric != "review_unexplained" {
		t.Fatalf("%v %+v", err, regs)
	}
}

func TestCheckBaseline(t *testing.T) {
	suite := Suite{Cases: []Case{{Name: "a"}, {Name: "b"}}}
	ok := &Report{Provider: "scripted", Cases: []CaseResult{{Name: "b"}}}
	if err := CheckBaseline(ok, suite, ""); err != nil {
		t.Fatal(err)
	}
	if CheckBaseline(ok, suite, "x/y") == nil {
		t.Error("a scripted baseline against a real run")
	}
	if CheckBaseline(&Report{Provider: "scripted", Cases: []CaseResult{{Name: "z"}}}, suite, "") == nil {
		t.Error("a baseline with no case in common")
	}
}
