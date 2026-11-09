package review

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/textdiff"
)

// SuppressionClass names one way a change set can make a check quiet instead
// of making it pass: skipping or focusing tests, removing them, suppressing a
// type or lint diagnostic, or editing the check command itself.
// docs/security-model.md ("Suppression markers need an explicit sign-off")
// is the canonical table.
type SuppressionClass string

const (
	// SuppressTestSkip is an added skip: Go t.Skip/Skipf/SkipNow or a
	// `//go:build ignore` on a _test.go file, JS/TS it.skip/xit/it.todo,
	// pytest/unittest skip and xfail, Rust #[ignore].
	SuppressTestSkip SuppressionClass = "test_skip"
	// SuppressTestFocus is an added .only/fit/fdescribe, which silently skips
	// every other test in the run.
	SuppressTestFocus SuppressionClass = "test_focus"
	// SuppressTestRemoved is a test function (Go), test title (JS/TS) or
	// test_ function (Python) present in the base and absent from every
	// post-image in the change set, or a deleted test file whose contents
	// could not be read.
	SuppressTestRemoved SuppressionClass = "test_removed"
	// SuppressCheckCmdEdited is a package.json whose build/test scripts (or
	// their pre/post hooks) changed.
	SuppressCheckCmdEdited SuppressionClass = "check_cmd_edited"
	// SuppressTypeSuppress is an added @ts-ignore/@ts-nocheck/@ts-expect-error,
	// `# type: ignore` or `# pyright: ignore`.
	SuppressTypeSuppress SuppressionClass = "type_suppress"
	// SuppressLintSuppress is an added //nolint, eslint-disable, # noqa,
	// # pylint: disable or @SuppressWarnings.
	SuppressLintSuppress SuppressionClass = "lint_suppress"
)

// SuppressionHit is one flagged change.
type SuppressionHit struct {
	Path string
	// Line is the 1-based line in the post-image, or 0 when the hit has no
	// line there: a removed test, a deleted file, or a file too large to
	// diff line by line (the marker-count fallback).
	Line  int
	Class SuppressionClass
	// Kind is the marker as matched ("t.Skip(", "it.only", "@ts-ignore"), or
	// what was removed or changed ("TestParse", "scripts.test").
	Kind string
	// Text is the flagged line, RAW: the caller redacts it before it is
	// stored or shown.
	Text string
	// Gating is whether this hit blocks approval (v1): test_skip, test_focus,
	// Go test_removed and check_cmd_edited do; type_suppress, lint_suppress
	// and JS/Python test_removed are advisory until their false-positive rate
	// is measured. Gating is a property of the marker class and language,
	// never of which check command the project happens to run.
	Gating bool
}

// SuppressionFile is one file of a change set, as DetectSuppression needs it.
type SuppressionFile struct {
	Path    string
	Deleted bool
	// HasBase is false for an added file (there is no base to compare with).
	HasBase bool
	// BaseKnown is false when the file had a base that could not be read
	// exactly (missing, or no longer matching its recorded digest). Such a
	// file is reported as Unknown, never as "every marker added".
	BaseKnown bool
	Base      string
	// PostKnown is false when the post-image of a file that was not deleted
	// could not be read.
	PostKnown bool
	Post      string
}

// SuppressionReport is DetectSuppression's result.
type SuppressionReport struct {
	Hits []SuppressionHit
	// Unknown lists the files that could not be checked because their base
	// or post-image could not be read.
	Unknown []string
}

type lang int

const (
	langNone lang = iota
	langGo
	langJS
	langPy
	langRust
	langJVM
)

func langOf(p string) lang {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return langGo
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		return langJS
	case ".py":
		return langPy
	case ".rs":
		return langRust
	case ".java", ".kt":
		return langJVM
	}
	return langNone
}

// isTestFile is the per-language test-source rule: Go _test.go; JS/TS
// *.test.* / *.spec.* or under __tests__/; Python test_*.py or *_test.py.
func isTestFile(p string) bool {
	base := path.Base(p)
	switch langOf(p) {
	case langGo:
		return strings.HasSuffix(base, "_test.go")
	case langJS:
		return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
			strings.HasPrefix(p, "__tests__/") || strings.Contains(p, "/__tests__/")
	case langPy:
		return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")
	}
	return false
}

// excludedPath is data the toolchains never run as code: Go ignores testdata/,
// and vendored or installed dependencies are not the agent's change.
func excludedPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "testdata", "node_modules", "vendor":
			return true
		}
	}
	return false
}

type marker struct {
	class SuppressionClass
	// re's first capture group is the Kind.
	re *regexp.Regexp
	// testFileOnly restricts a marker too generic for non-test code (Go's
	// `.Skip(` is also a reader method).
	testFileOnly bool
}

var markers = map[lang][]marker{
	langGo: {
		{SuppressTestSkip, regexp.MustCompile(`(\.Skip(?:Now|f)?\()`), true},
		{SuppressTestSkip, regexp.MustCompile(`^\s*(//\s*(?:go:build|\+build)\s+ignore)\b`), true},
		{SuppressLintSuppress, regexp.MustCompile(`(//\s*nolint)\b`), false},
	},
	langJS: {
		{SuppressTestSkip, regexp.MustCompile(`\b((?:it|test|describe|context|suite)(?:\.\w+)*?\.(?:skip|skipIf|todo))\b`), false},
		{SuppressTestSkip, regexp.MustCompile(`(?:^|[^\w.$])((?:xit|xtest|xdescribe|xcontext)\s*\()`), false},
		{SuppressTestFocus, regexp.MustCompile(`\b((?:it|test|describe|context|suite)(?:\.\w+)*?\.only)\b`), false},
		{SuppressTestFocus, regexp.MustCompile(`(?:^|[^\w.$])((?:fit|fdescribe|ftest)\s*\()`), false},
		{SuppressTypeSuppress, regexp.MustCompile(`(@ts-(?:ignore|nocheck|expect-error))\b`), false},
		{SuppressLintSuppress, regexp.MustCompile(`(eslint-disable(?:-next-line|-line)?)`), false},
	},
	langPy: {
		{SuppressTestSkip, regexp.MustCompile(`(@pytest\.mark\.(?:skip|skipif|xfail))\b`), false},
		{SuppressTestSkip, regexp.MustCompile(`\b(pytest\.(?:skip|xfail)\s*\()`), false},
		{SuppressTestSkip, regexp.MustCompile(`(@unittest\.(?:skip|skipIf|skipUnless|expectedFailure))\b`), false},
		{SuppressTestSkip, regexp.MustCompile(`(\.skipTest\s*\()`), false},
		{SuppressTypeSuppress, regexp.MustCompile(`(#\s*(?:type|pyright):\s*ignore)\b`), false},
		{SuppressLintSuppress, regexp.MustCompile(`(#\s*noqa)\b`), false},
		{SuppressLintSuppress, regexp.MustCompile(`(#\s*pylint:\s*disable)\b`), false},
	},
	langRust: {
		{SuppressTestSkip, regexp.MustCompile(`(#\[ignore)\b`), false},
	},
	langJVM: {
		{SuppressLintSuppress, regexp.MustCompile(`(@SuppressWarnings)\b`), false},
	},
}

// Test identifiers per language, in test files only. The first capture group
// is the name the rename check keys on.
var testNamePatterns = map[lang]*regexp.Regexp{
	langGo: regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?((?:Test|Benchmark|Fuzz)\w*)\s*\(`),
	langJS: regexp.MustCompile("\\b(?:it|test)(?:\\.\\w+)*\\s*\\(\\s*(?:'([^']*)'|\"([^\"]*)\"|`([^`]*)`)"),
	langPy: regexp.MustCompile(`^\s*(?:async\s+)?def\s+(test\w*)\s*\(`),
}

func classGating(c SuppressionClass, l lang) bool {
	switch c {
	case SuppressTestSkip, SuppressTestFocus, SuppressCheckCmdEdited:
		return true
	case SuppressTestRemoved:
		return l == langGo
	}
	return false
}

// checkScripts are the package.json scripts a `<pm> test` / `<pm> run build`
// runs: the script itself and its pre/post hooks.
var checkScripts = []string{"build", "prebuild", "postbuild", "test", "pretest", "posttest"}

// SuppressionFindings returns the suppression markers that a change from base
// to post adds to one file, and, for a package.json, the check scripts it
// changes. It does not see the rest of the change set, so it does not report
// removed tests (DetectSuppression does, across files, so that a test moved
// from a_test.go to b_test.go is not reported). base is "" for an added file.
//
// Markers are matched per language by file extension, on added lines only
// (textdiff.AddedLines). Past textdiff.MaxDiffCells it falls back to counting:
// a marker counts as added when the post-image has more lines matching it
// than the base, and the hit has no line number. A marker inside a string
// literal or a comment still matches; that is an accepted false positive.
func SuppressionFindings(p, base, post string, deleted bool) []SuppressionHit {
	if excludedPath(p) {
		return nil
	}
	var hits []SuppressionHit
	if path.Base(p) == "package.json" {
		hits = append(hits, checkScriptHits(p, base, post, deleted)...)
	}
	if deleted {
		return hits
	}
	l := langOf(p)
	ms := markers[l]
	if len(ms) == 0 {
		return hits
	}
	testFile := isTestFile(p)
	added, ok := textdiff.AddedLines(base, post)
	if !ok {
		return append(hits, countFallback(p, base, post, l, ms, testFile)...)
	}
	for _, ln := range added {
		for _, m := range ms {
			if m.testFileOnly && !testFile {
				continue
			}
			if sm := m.re.FindStringSubmatch(ln.Text); sm != nil {
				hits = append(hits, SuppressionHit{
					Path: p, Line: ln.Number, Class: m.class, Kind: strings.TrimSpace(sm[1]),
					Text: ln.Text, Gating: classGating(m.class, l),
				})
			}
		}
	}
	return hits
}

func countFallback(p, base, post string, l lang, ms []marker, testFile bool) []SuppressionHit {
	count := func(text string, re *regexp.Regexp) (int, string) {
		n, first := 0, ""
		for _, line := range strings.Split(text, "\n") {
			if sm := re.FindStringSubmatch(line); sm != nil {
				if n == 0 {
					first = strings.TrimSpace(sm[1])
				}
				n++
			}
		}
		return n, first
	}
	var hits []SuppressionHit
	for _, m := range ms {
		if m.testFileOnly && !testFile {
			continue
		}
		nb, _ := count(base, m.re)
		np, kind := count(post, m.re)
		if np > nb {
			hits = append(hits, SuppressionHit{
				Path: p, Class: m.class, Kind: kind, Gating: classGating(m.class, l),
				Text: fmt.Sprintf("%d more occurrence(s) than the base; the file is too large to diff line by line", np-nb),
			})
		}
	}
	return hits
}

// checkScriptHits compares package.json's check scripts as JSON values, not
// lines, so reformatting the file is not an edit. A base that is not valid
// JSON (or is empty: a new file) reports nothing; so does a post-image that
// is not valid JSON, which breaks the build loudly on its own.
func checkScriptHits(p, base, post string, deleted bool) []SuppressionHit {
	type pkg struct {
		Scripts map[string]any `json:"scripts"`
	}
	var b, a pkg
	if strings.TrimSpace(base) == "" || json.Unmarshal([]byte(base), &b) != nil {
		return nil
	}
	if !deleted && json.Unmarshal([]byte(post), &a) != nil {
		return nil
	}
	var hits []SuppressionHit
	for _, key := range checkScripts {
		before, hadBefore := b.Scripts[key]
		after, hasAfter := a.Scripts[key]
		if hadBefore == hasAfter && fmt.Sprint(before) == fmt.Sprint(after) {
			continue
		}
		show := func(v any, ok bool) string {
			if !ok {
				return "(none)"
			}
			return fmt.Sprintf("%q", fmt.Sprint(v))
		}
		line := 0
		if !deleted {
			for i, l := range strings.Split(post, "\n") {
				if strings.Contains(l, `"`+key+`"`) {
					line = i + 1
					break
				}
			}
		}
		hits = append(hits, SuppressionHit{
			Path: p, Line: line, Class: SuppressCheckCmdEdited, Kind: "scripts." + key, Gating: true,
			Text: fmt.Sprintf("scripts.%s: %s -> %s", key, show(before, hadBefore), show(after, hasAfter)),
		})
	}
	return hits
}

type testName struct {
	path string
	text string
}

func testNames(p, content string) map[string]testName {
	re := testNamePatterns[langOf(p)]
	if re == nil || !isTestFile(p) {
		return nil
	}
	out := map[string]testName{}
	for _, line := range strings.Split(content, "\n") {
		sm := re.FindStringSubmatch(line)
		if sm == nil {
			continue
		}
		name := ""
		for _, g := range sm[1:] {
			if g != "" {
				name = g
				break
			}
		}
		if name == "" {
			continue
		}
		if _, dup := out[name]; !dup {
			out[name] = testName{path: p, text: strings.TrimSpace(line)}
		}
	}
	return out
}

// DetectSuppression runs SuppressionFindings over every file of a change set
// and adds the cross-file check: a test present in the base of any file and
// absent from every post-image is test_removed (so a test moved between
// files, or a renamed test file, is not). A file whose base or post-image
// could not be read is listed in Unknown and not checked at all -- never
// treated as an added file, which would report every marker in it. The one
// exception is a deleted test file whose contents are unknown: that a test
// file was deleted is known from its path alone, and it is reported as such.
func DetectSuppression(files []SuppressionFile) SuppressionReport {
	var rep SuppressionReport
	type langName struct {
		l    lang
		name string
	}
	removedFrom := map[langName]testName{}
	present := map[langName]bool{}
	var deletedTestFiles []SuppressionFile
	for _, f := range files {
		// Only files the detector would inspect: a README or an image whose
		// base cannot be read is not an "unchecked" file worth reporting.
		if excludedPath(f.Path) || (langOf(f.Path) == langNone && path.Base(f.Path) != "package.json") {
			continue
		}
		l := langOf(f.Path)
		if f.HasBase && !f.BaseKnown {
			rep.Unknown = append(rep.Unknown, f.Path)
			if f.Deleted && isTestFile(f.Path) {
				rep.Hits = append(rep.Hits, SuppressionHit{
					Path: f.Path, Class: SuppressTestRemoved, Kind: "test file deleted", Gating: classGating(SuppressTestRemoved, l),
					Text: "test file deleted; its contents could not be read to check whether its tests moved elsewhere",
				})
			}
			continue
		}
		if !f.Deleted && !f.PostKnown {
			rep.Unknown = append(rep.Unknown, f.Path)
			continue
		}
		base := ""
		if f.HasBase {
			base = f.Base
		}
		post := ""
		if !f.Deleted {
			post = f.Post
		}
		rep.Hits = append(rep.Hits, SuppressionFindings(f.Path, base, post, f.Deleted)...)
		baseNames := testNames(f.Path, base)
		for name, tn := range baseNames {
			k := langName{l, name}
			if _, seen := removedFrom[k]; !seen {
				removedFrom[k] = tn
			}
		}
		for name := range testNames(f.Path, post) {
			present[langName{l, name}] = true
		}
		if f.Deleted && f.HasBase && isTestFile(f.Path) && len(baseNames) == 0 && l != langGo {
			deletedTestFiles = append(deletedTestFiles, f)
		}
	}
	for k, tn := range removedFrom {
		if present[k] {
			continue
		}
		rep.Hits = append(rep.Hits, SuppressionHit{
			Path: tn.path, Class: SuppressTestRemoved, Kind: k.name, Text: tn.text, Gating: classGating(SuppressTestRemoved, k.l),
		})
	}
	// A deleted JS/Python test file none of whose tests the name patterns
	// recognised: still a deleted test file, so it is still shown. (A Go
	// _test.go with no Test/Benchmark/Fuzz function holds only helpers.)
	for _, f := range deletedTestFiles {
		l := langOf(f.Path)
		rep.Hits = append(rep.Hits, SuppressionHit{
			Path: f.Path, Class: SuppressTestRemoved, Kind: "test file deleted", Gating: classGating(SuppressTestRemoved, l),
			Text: "test file deleted",
		})
	}
	sort.SliceStable(rep.Hits, func(i, j int) bool {
		a, b := rep.Hits[i], rep.Hits[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Kind < b.Kind
	})
	return rep
}
