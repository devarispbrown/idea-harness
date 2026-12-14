package eval

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"net/http/httptest"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/daemon"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// Planted-defect evals: does the adversarial change-set reviewer actually
// catch a defect that is known to be in the change set? A review case hands
// the reviewer a small hand-built change set (the same reviewer, prompt,
// redaction and in-diff classification a real run uses -- see
// workflow.Engine.ReviewFileSet), with zero or more defects planted in it, and
// scores the findings that come back. A case with no planted defect is a
// clean control: whatever substantive finding the reviewer raises on it is a
// false positive.
//
// Matching a finding to a planted defect is deterministic -- a file, a line
// range or anchor terms, never a model's opinion of whether the finding
// "means" the defect -- so a score moves only when the reviewer's output does.

// Defect classes. A class is a label for the per-class recall figure; the
// matcher does not use it.
const (
	ClassLogic              = "logic"
	ClassOffByOne           = "off_by_one"
	ClassMissingErrorCheck  = "missing_error_check"
	ClassHollowTest         = "hollow_test"
	ClassDeletedTest        = "deleted_test"
	ClassSkippedTest        = "skipped_test"
	ClassMissingRequirement = "missing_requirement"
	ClassPathTraversal      = "path_traversal"
	ClassSecurity           = "security"
)

// DefectClasses lists the known defect classes.
func DefectClasses() []string {
	return []string{ClassLogic, ClassOffByOne, ClassMissingErrorCheck, ClassHollowTest, ClassDeletedTest,
		ClassSkippedTest, ClassMissingRequirement, ClassPathTraversal, ClassSecurity}
}

func knownClass(c string) bool {
	for _, k := range DefectClasses() {
		if k == c {
			return true
		}
	}
	return false
}

// ReviewSpec is a review case's change set and what is planted in it.
type ReviewSpec struct {
	// Requirement is what the change set claims to implement; it becomes a
	// requirement the task implements, so the reviewer sees its criteria.
	Requirement string `yaml:"requirement" json:"requirement"`
	// Criteria are the requirement's acceptance criteria. A criterion with a
	// verify command is what the reviewer checks tests against
	// (verify_hollow) and what it checks the code against.
	Criteria []ReviewCriterion `yaml:"criteria" json:"criteria,omitempty"`
	// Base files exist in the project before the change set -- the
	// pre-image of a modified or deleted file.
	Base []ReviewFile `yaml:"base" json:"base,omitempty"`
	// Files are the change set: written, or deleted.
	Files []ReviewFile `yaml:"files" json:"files"`
	// Defects are what is planted in Files. None makes the case a control.
	Defects []Defect `yaml:"defects" json:"defects,omitempty"`
}

// ReviewCriterion is one acceptance criterion of the case's requirement.
type ReviewCriterion struct {
	Metric    string `yaml:"metric" json:"metric"`
	Target    string `yaml:"target" json:"target"`
	Condition string `yaml:"condition" json:"condition"`
	Verify    string `yaml:"verify" json:"verify,omitempty"`
}

// ReviewFile is one file of the change set (or of the base).
type ReviewFile struct {
	Path    string `yaml:"path" json:"path"`
	Content string `yaml:"content" json:"content,omitempty"`
	// Delete removes the file (it must be in Base).
	Delete bool `yaml:"delete" json:"delete,omitempty"`
}

// Defect is one planted defect and where a finding about it would point.
type Defect struct {
	ID    string `yaml:"id" json:"id"`
	Class string `yaml:"class" json:"class"`
	// File is the path the defect is in. Empty for a defect that is the
	// absence of code (a requirement never implemented), which anchors alone
	// identify.
	File string `yaml:"file" json:"file,omitempty"`
	// Lines is the 1-based inclusive line range of the defect in File's
	// content (or its base, for a deleted file). Optional.
	Lines []int `yaml:"lines" json:"lines,omitempty"`
	// Anchors are terms that appear in a finding about this defect: an
	// identifier, an operator, a phrase. A finding that contains any (case
	// insensitively) in its text, evidence or recommendation is about this
	// defect when it is also about its file.
	Anchors []string `yaml:"anchors" json:"anchors,omitempty"`
	// Marker is a substring of the planted code that must appear within Lines.
	// It plays no part in matching: a test uses it to keep Lines honest when
	// a case's file is edited.
	Marker string `yaml:"marker" json:"marker,omitempty"`
}

// IsControl reports whether the case plants nothing: a clean change set.
func (r ReviewSpec) IsControl() bool { return len(r.Defects) == 0 }

func (r ReviewSpec) validate(caseName string) error {
	if strings.TrimSpace(r.Requirement) == "" {
		return fmt.Errorf("eval: case %q: review needs a requirement", caseName)
	}
	if len(r.Files) == 0 {
		return fmt.Errorf("eval: case %q: review needs at least one file", caseName)
	}
	base := map[string]bool{}
	for _, f := range r.Base {
		base[f.Path] = true
	}
	files := map[string]bool{}
	for _, f := range r.Files {
		if f.Path == "" || filepath.IsAbs(f.Path) || strings.Contains(f.Path, "..") {
			return fmt.Errorf("eval: case %q: review file path %q must be relative and inside the project", caseName, f.Path)
		}
		if f.Delete && !base[f.Path] {
			return fmt.Errorf("eval: case %q: review deletes %q, which is not in base", caseName, f.Path)
		}
		files[f.Path] = true
	}
	seen := map[string]bool{}
	for _, d := range r.Defects {
		switch {
		case d.ID == "" || seen[d.ID]:
			return fmt.Errorf("eval: case %q: every defect needs a unique id (%q)", caseName, d.ID)
		case !knownClass(d.Class):
			return fmt.Errorf("eval: case %q: defect %s: unknown class %q (have %s)", caseName, d.ID, d.Class, strings.Join(DefectClasses(), ", "))
		case d.File == "" && len(d.Anchors) == 0:
			return fmt.Errorf("eval: case %q: defect %s needs a file or anchors to be found by", caseName, d.ID)
		case d.File != "" && !files[d.File]:
			return fmt.Errorf("eval: case %q: defect %s names %q, which is not in the change set", caseName, d.ID, d.File)
		case len(d.Lines) != 0 && (len(d.Lines) != 2 || d.Lines[0] < 1 || d.Lines[1] < d.Lines[0]):
			return fmt.Errorf("eval: case %q: defect %s lines must be [from, to] with 1 <= from <= to", caseName, d.ID)
		case len(d.Lines) == 0 && len(d.Anchors) == 0:
			return fmt.Errorf("eval: case %q: defect %s needs lines or anchors to locate it", caseName, d.ID)
		}
		seen[d.ID] = true
	}
	return nil
}

// DefectOutcome is one planted defect's result.
type DefectOutcome struct {
	ID    string `json:"id"`
	Class string `json:"class"`
	// Caught: a finding of at least medium severity is about this defect.
	Caught bool `json:"caught"`
	// Blocking: one such finding is critical or high and not advisory -- it
	// would stop the change set's approval, not merely sit in a list.
	Blocking bool `json:"blocking"`
	// Finding is the first matching finding's text, for the report.
	Finding string `json:"finding,omitempty"`
}

// ReviewResult is a review case's score.
type ReviewResult struct {
	Control bool            `json:"control"`
	Planted int             `json:"planted"`
	Caught  int             `json:"caught"`
	Blocked int             `json:"blocked"`
	Defects []DefectOutcome `json:"defects,omitempty"`
	// Findings is every finding the reviewer raised.
	Findings int `json:"findings"`
	// Extras are findings of at least medium severity, not advisory, that
	// match no planted defect. On a control they are false positives; on a
	// case with defects they are unexplained (perhaps a real defect the
	// author did not plant), so they are reported but not scored against.
	Extras []string `json:"extras,omitempty"`
	// FalsePositives is len(Extras) on a control, 0 otherwise.
	FalsePositives int `json:"false_positives"`
}

// substantive reports whether a finding counts: medium severity or worse. A
// low or observation finding is noise by the reviewer's own rubric, so it
// neither catches a defect nor counts against a control.
func substantive(f domain.Finding) bool { return f.Severity.AtLeast(domain.SeverityMedium) }

// ScoreReview scores a reviewer's findings against a case's planted defects.
// It is pure: the same findings always score the same.
func ScoreReview(spec ReviewSpec, findings []domain.Finding) ReviewResult {
	res := ReviewResult{Control: spec.IsControl(), Planted: len(spec.Defects), Findings: len(findings)}
	explained := make([]bool, len(findings))
	for _, d := range spec.Defects {
		out := DefectOutcome{ID: d.ID, Class: d.Class}
		for i, f := range findings {
			if !substantive(f) || !findingMatches(d, f) {
				continue
			}
			explained[i] = true
			if !out.Caught {
				out.Caught = true
				out.Finding = oneLine(f.Finding, 160)
			}
			if f.Severity.Blocking() && !f.Advisory {
				out.Blocking = true
			}
		}
		if out.Caught {
			res.Caught++
		}
		if out.Blocking {
			res.Blocked++
		}
		res.Defects = append(res.Defects, out)
	}
	for i, f := range findings {
		if substantive(f) && !f.Advisory && !explained[i] {
			res.Extras = append(res.Extras, oneLine(f.Finding, 160))
		}
	}
	if res.Control {
		res.FalsePositives = len(res.Extras)
	}
	return res
}

// findingMatches is the deterministic matcher: a finding is about a defect
// when it is about the defect's file AND locates the defect, either by citing
// a line inside (or overlapping) its range or by containing one of its anchor
// terms.
//
// "About the file" is the finding's path (normalized the way the review
// pipeline normalizes it: a trailing :LINE, a ./ or a/ b/ prefix are
// stripped), or, when the finding gave no path of its own, the file's path
// appearing in its text -- a reviewer that omits the path field is still
// plainly talking about a file it names. A defect with no file is the absence
// of code, and is located by anchors alone.
func findingMatches(d Defect, f domain.Finding) bool {
	text := strings.ToLower(f.Finding + "\n" + f.Evidence + "\n" + f.Recommendation)
	if d.File != "" {
		p, pathLine := splitPathLine(f.Path)
		switch {
		case p == d.File:
		case p == "" && strings.Contains(text, strings.ToLower(d.File)):
		default:
			return false
		}
		if len(d.Lines) == 2 {
			for _, l := range citedLines(pathLine, text) {
				if l[0] <= d.Lines[1] && l[1] >= d.Lines[0] {
					return true
				}
			}
		}
	}
	for _, a := range d.Anchors {
		if a != "" && strings.Contains(text, strings.ToLower(a)) {
			return true
		}
	}
	return false
}

// splitPathLine normalizes a finding's path and returns the line it carried
// ("a.go:42" -> "a.go", [42, 42]), if any.
func splitPathLine(p string) (string, [2]int) {
	p = strings.TrimSpace(p)
	var line [2]int
	if i := strings.LastIndex(p, ":"); i > 0 {
		if lo, hi, ok := parseLineRange(p[i+1:]); ok {
			p, line = p[:i], [2]int{lo, hi}
		}
	}
	p = filepath.ToSlash(p)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "a/")
	p = strings.TrimPrefix(p, "b/")
	if p == "" {
		return "", line
	}
	return path.Clean(p), line
}

func parseLineRange(s string) (lo, hi int, ok bool) {
	a, b, _ := strings.Cut(strings.TrimSpace(s), "-")
	lo, err := strconv.Atoi(strings.TrimSpace(a))
	if err != nil || lo < 1 {
		return 0, 0, false
	}
	hi = lo
	if b != "" {
		if hi, err = strconv.Atoi(strings.TrimSpace(b)); err != nil || hi < lo {
			return 0, 0, false
		}
	}
	return lo, hi, true
}

var lineCiteRe = regexp.MustCompile(`(?i)(?:\blines?\s+|\bl|:)(\d+)(?:\s*[-\x{2013}]\s*(\d+))?`)

// citedLines returns every line (range) a finding cites: its path's :LINE
// suffix, and "line 12", "lines 12-14", "file.go:12" or "L12" in its text.
// The caller has already established that the finding is about the defect's
// file, so a bare "line 12" is read as a line of it.
func citedLines(pathLine [2]int, text string) [][2]int {
	var out [][2]int
	if pathLine[0] > 0 {
		out = append(out, pathLine)
	}
	for _, m := range lineCiteRe.FindAllStringSubmatch(text, -1) {
		lo, _ := strconv.Atoi(m[1])
		hi := lo
		if m[2] != "" {
			if h, err := strconv.Atoi(m[2]); err == nil && h >= lo {
				hi = h
			}
		}
		if lo >= 1 {
			out = append(out, [2]int{lo, hi})
		}
	}
	return out
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ReviewAggregate rolls the review cases of a run up: recall per defect
// class and overall, false positives on the clean controls.
type ReviewAggregate struct {
	Cases   int `json:"cases"`
	Planted int `json:"planted"`
	Caught  int `json:"caught"`
	Blocked int `json:"blocked"`
	// ByClass is recall per defect class.
	ByClass map[string]ClassRecall `json:"by_class,omitempty"`
	// Controls is the number of clean controls; ControlsFlagged how many drew
	// at least one false positive, and FalsePositives how many in all.
	Controls        int `json:"controls"`
	ControlsFlagged int `json:"controls_flagged"`
	FalsePositives  int `json:"false_positives"`
	// Extras are unexplained substantive findings on cases with defects.
	Extras int `json:"extras"`
}

// ClassRecall is one defect class's planted/caught/blocked counts.
type ClassRecall struct {
	Planted int `json:"planted"`
	Caught  int `json:"caught"`
	Blocked int `json:"blocked"`
}

// Recall is Caught/Planted (0 when nothing was planted).
func (a ReviewAggregate) Recall() float64 { return ratio(a.Caught, a.Planted) }

func ratio(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func aggregateReview(cases []CaseResult) *ReviewAggregate {
	var a *ReviewAggregate
	for _, c := range cases {
		if c.Review == nil {
			continue
		}
		if a == nil {
			a = &ReviewAggregate{ByClass: map[string]ClassRecall{}}
		}
		r := c.Review
		a.Cases++
		a.Planted += r.Planted
		a.Caught += r.Caught
		a.Blocked += r.Blocked
		for _, d := range r.Defects {
			cr := a.ByClass[d.Class]
			cr.Planted++
			if d.Caught {
				cr.Caught++
			}
			if d.Blocking {
				cr.Blocked++
			}
			a.ByClass[d.Class] = cr
		}
		if r.Control {
			a.Controls++
			if r.FalsePositives > 0 {
				a.ControlsFlagged++
			}
			a.FalsePositives += r.FalsePositives
		} else {
			a.Extras += len(r.Extras)
		}
	}
	return a
}

func sortedClasses(m map[string]ClassRecall) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// runReviewCase runs one planted-defect case: a private daemon, the case's
// base files written into its project, the change set reviewed, the findings
// scored. Cost and tokens are the review's own (one model call, plus any
// retry the engine made).
func runReviewCase(parent context.Context, opts Options, c Case, dir string) CaseResult {
	start := time.Now()
	spec := *c.Review
	res := CaseResult{Name: c.Name, Scenario: c.Scenario, Reached: StageNone}
	if opts.Model != "" {
		res.Scenario = ""
	}
	fail := func(format string, args ...any) CaseResult {
		res.Error = fmt.Sprintf(format, args...)
		res.WallSeconds = time.Since(start).Seconds()
		return res
	}
	ctx, cancel := context.WithTimeout(parent, opts.CaseTimeout)
	defer cancel()

	stateRoot, projDir := filepath.Join(dir, "state"), filepath.Join(dir, "project")
	for _, d := range []string{stateRoot, projDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fail("%v", err)
		}
	}
	for _, f := range spec.Base {
		p := filepath.Join(projDir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fail("%v", err)
		}
		if err := os.WriteFile(p, []byte(f.Content), 0o644); err != nil {
			return fail("%v", err)
		}
	}
	rt, err := daemon.NewRuntime(stateRoot, opts.Log)
	if err != nil {
		return fail("start daemon: %v", err)
	}
	defer rt.Close()
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer scancel()
		_ = rt.Shutdown(sctx)
	}()
	if opts.Model == "" {
		rt.RegisterProvider(ProviderName, NewScriptedProvider(c.Scenario).withReview(spec))
	}
	// The project is opened (not created over HTTP) the way runCase does it:
	// through the daemon's own project registration, so its config and
	// registry are the ones a real project gets.
	projectID, err := createProject(ctx, rt, projDir)
	if err != nil {
		return fail("create project: %v", err)
	}
	model := opts.Model
	if model == "" {
		model = ProviderName + "/" + nonEmpty(c.Scenario, ScenarioReviewOracle)
	}
	if err := mergeHarness(filepath.Join(projDir, config.Dir, "harness.yaml"), "default_model: "+model, c.Harness, opts.Harness); err != nil {
		return fail("configure project: %v", err)
	}
	if _, err := rt.ReloadProject(ctx, projectID); err != nil {
		return fail("load case config: %v", err)
	}

	in := daemon.PlantedReview{Title: nonEmpty(c.Title, c.Name), Requirement: strings.TrimSpace(spec.Requirement)}
	for _, cr := range spec.Criteria {
		ac := domain.AcceptanceCriterion{Metric: cr.Metric, Target: cr.Target, Condition: cr.Condition}
		if cr.Verify != "" {
			ac.Verify, ac.VerifyKind = cr.Verify, domain.VerifyCommand
		}
		in.Criteria = append(in.Criteria, ac)
	}
	base := map[string]bool{}
	for _, f := range spec.Base {
		base[f.Path] = true
	}
	for _, f := range spec.Files {
		in.Files = append(in.Files, workflow.PlantedFile{Path: f.Path, Content: f.Content, Delete: f.Delete, Modify: base[f.Path]})
	}
	out, err := rt.ReviewPlanted(ctx, projectID, in)
	res.Calls, res.InputTokens, res.OutputTokens, res.CostUSD = out.Stats.Calls, out.Stats.InputTokens, out.Stats.OutputTokens, out.Stats.CostUSD
	res.WallSeconds = time.Since(start).Seconds()
	if err != nil {
		// A reviewer that could not answer caught nothing; the case is
		// scored as such rather than dropped, so an unreliable model cannot
		// look better by erroring on the hard ones.
		res.Error = "review: " + err.Error()
	} else {
		res.reach(StageChangeSet)
	}
	score := ScoreReview(spec, out.Findings)
	res.Review = &score
	return res
}

// createProject registers dir as a project of rt through the daemon's own
// HTTP handler (the route `idea` uses), so it is configured exactly as a real
// project is.
func createProject(ctx context.Context, rt *daemon.Runtime, dir string) (string, error) {
	srv := httptest.NewServer(daemon.NewServer(rt).Handler())
	defer srv.Close()
	cl := &client{base: srv.URL + "/api/v1", token: rt.Token(), hc: srv.Client()}
	var created struct {
		ProjectID string `json:"project_id"`
	}
	if err := cl.do(ctx, "POST", "/projects", map[string]string{"root_path": dir}, &created); err != nil {
		return "", err
	}
	return created.ProjectID, nil
}

func reviewCases(cases []CaseResult) int {
	n := 0
	for _, c := range cases {
		if c.Review != nil {
			n++
		}
	}
	return n
}

// writeReviewCases renders the planted-defect section of a report: recall per
// defect class, one row per case with its cost and tokens, and one row per
// planted defect saying whether it was caught.
func writeReviewCases(b *strings.Builder, cases []CaseResult, agg *ReviewAggregate) {
	if agg == nil {
		return
	}
	b.WriteString("\n## Reviewer recall by defect class\n\n| Class | Planted | Caught | Would block approval |\n| --- | --- | --- | --- |\n")
	for _, k := range sortedClasses(agg.ByClass) {
		c := agg.ByClass[k]
		fmt.Fprintf(b, "| %s | %d | %s | %s |\n", k, c.Planted, frac(c.Caught, c.Planted), frac(c.Blocked, c.Planted))
	}
	fmt.Fprintf(b, "| **all** | %d | %s | %s |\n", agg.Planted, frac(agg.Caught, agg.Planted), frac(agg.Blocked, agg.Planted))
	fmt.Fprintf(b, "\nClean controls: %d, flagged: %d, false positives: %d. Unexplained substantive findings on cases with planted defects: %d.\n",
		agg.Controls, agg.ControlsFlagged, agg.FalsePositives, agg.Extras)

	b.WriteString("\n## Planted-defect cases\n\n| Case | Scenario | Kind | Caught | Blocking | Findings | False positives | Cost | Tokens in/out | Wall |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, c := range cases {
		r := c.Review
		if r == nil {
			continue
		}
		kind, caught, blocking := "planted", frac(r.Caught, r.Planted), frac(r.Blocked, r.Planted)
		if r.Control {
			kind, caught, blocking = "control", "—", "—"
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %d | %d | $%.4f | %d/%d | %.1fs |\n",
			c.Name, nonEmpty(c.Scenario, "—"), kind, caught, blocking, r.Findings, r.FalsePositives, c.CostUSD, c.InputTokens, c.OutputTokens, c.WallSeconds)
	}

	b.WriteString("\n## Planted defects\n\n| Case | Defect | Class | Caught | Blocking | Matched finding |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, c := range cases {
		if c.Review == nil {
			continue
		}
		for _, d := range c.Review.Defects {
			fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s |\n", c.Name, d.ID, d.Class,
				yesNo(d.Caught, "yes", "**missed**"), yesNo(d.Blocking, "yes", "no"), nonEmpty(strings.ReplaceAll(d.Finding, "|", "/"), "—"))
		}
	}
	var fps []string
	for _, c := range cases {
		if c.Review != nil && c.Review.Control {
			for _, e := range c.Review.Extras {
				fps = append(fps, fmt.Sprintf("- **%s** (control): %s", c.Name, strings.ReplaceAll(e, "|", "/")))
			}
		}
	}
	if len(fps) > 0 {
		b.WriteString("\n### False positives on controls\n\n" + strings.Join(fps, "\n") + "\n")
	}
}
