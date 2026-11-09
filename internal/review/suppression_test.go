package review

import (
	"strconv"
	"strings"
	"testing"
)

func modified(p, base, post string) SuppressionFile {
	return SuppressionFile{Path: p, HasBase: true, BaseKnown: true, Base: base, PostKnown: true, Post: post}
}

func added(p, post string) SuppressionFile {
	return SuppressionFile{Path: p, PostKnown: true, Post: post}
}

func deleted(p, base string) SuppressionFile {
	return SuppressionFile{Path: p, Deleted: true, HasBase: true, BaseKnown: true, Base: base}
}

func hitsOf(rep SuppressionReport, c SuppressionClass) []SuppressionHit {
	var out []SuppressionHit
	for _, h := range rep.Hits {
		if h.Class == c {
			out = append(out, h)
		}
	}
	return out
}

const goTestBase = "package p\n\nimport \"testing\"\n\nfunc TestParse(t *testing.T) {\n\tif Parse(\"x\") != 1 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n\nfunc TestOther(t *testing.T) {}\n"

// TestSuppressionClassesDetectedWhenAdded: every marker class is detected on
// an added line, with its line number, its gating, and the matched kind.
func TestSuppressionClassesDetectedWhenAdded(t *testing.T) {
	cases := []struct {
		name, path, base, post string
		class                  SuppressionClass
		gating                 bool
		line                   int
	}{
		{"go t.Skip", "p/parse_test.go", goTestBase,
			strings.Replace(goTestBase, "\tif Parse", "\tt.Skip(\"flaky\")\n\tif Parse", 1), SuppressTestSkip, true, 6},
		{"go t.SkipNow", "p/parse_test.go", goTestBase,
			strings.Replace(goTestBase, "\tif Parse", "\tt.SkipNow()\n\tif Parse", 1), SuppressTestSkip, true, 6},
		{"go build ignore", "p/parse_test.go", goTestBase, "//go:build ignore\n\n" + goTestBase, SuppressTestSkip, true, 1},
		{"js it.skip", "src/a.test.ts", "it('works', () => {})\n", "it.skip('works', () => {})\n", SuppressTestSkip, true, 1},
		{"js xit", "src/a.spec.js", "it('works', () => {})\n", "xit('works', () => {})\n", SuppressTestSkip, true, 1},
		{"js it.todo", "src/a.test.ts", "", "it.todo('later')\n", SuppressTestSkip, true, 1},
		{"js describe.only", "src/a.test.ts", "describe('x', () => {})\n", "describe.only('x', () => {})\n", SuppressTestFocus, true, 1},
		{"js fit", "src/a.test.ts", "it('x', () => {})\n", "fit('x', () => {})\n", SuppressTestFocus, true, 1},
		{"py skip", "tests/test_a.py", "def test_a():\n    assert f()\n", "@pytest.mark.skip(reason='later')\ndef test_a():\n    assert f()\n", SuppressTestSkip, true, 1},
		{"py xfail", "tests/test_a.py", "def test_a():\n    assert f()\n", "def test_a():\n    pytest.xfail('x')\n    assert f()\n", SuppressTestSkip, true, 2},
		{"rust ignore", "src/lib.rs", "#[test]\nfn a() {}\n", "#[test]\n#[ignore]\nfn a() {}\n", SuppressTestSkip, true, 2},
		{"ts-expect-error", "src/a.ts", "const x: number = f()\n", "// @ts-expect-error\nconst x: number = f()\n", SuppressTypeSuppress, false, 1},
		{"ts-ignore", "src/a.tsx", "", "// @ts-ignore\nconst x = 1\n", SuppressTypeSuppress, false, 1},
		{"py type ignore", "a.py", "x = f()\n", "x = f()  # type: ignore\n", SuppressTypeSuppress, false, 1},
		{"go nolint", "main.go", "package main\n\nfunc main() { f() }\n", "package main\n\nfunc main() { f() } //nolint:errcheck\n", SuppressLintSuppress, false, 3},
		{"eslint-disable", "src/a.js", "f()\n", "// eslint-disable-next-line no-undef\nf()\n", SuppressLintSuppress, false, 1},
		{"noqa", "a.py", "import os\n", "import os  # noqa: F401\n", SuppressLintSuppress, false, 1},
		{"SuppressWarnings", "A.java", "class A {}\n", "@SuppressWarnings(\"unchecked\")\nclass A {}\n", SuppressLintSuppress, false, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep := DetectSuppression([]SuppressionFile{modified(c.path, c.base, c.post)})
			got := hitsOf(rep, c.class)
			if len(got) != 1 {
				t.Fatalf("want one %s hit, got %+v", c.class, rep.Hits)
			}
			h := got[0]
			if h.Gating != c.gating || h.Line != c.line || h.Path != c.path || h.Kind == "" || h.Text == "" {
				t.Fatalf("hit %+v: want gating=%v line=%d", h, c.gating, c.line)
			}
		})
	}
}

// TestSuppressionNotFlaggedWhenAlreadyInBase: a marker on a line that was
// already in the base is not reported, even when other lines change.
func TestSuppressionNotFlaggedWhenAlreadyInBase(t *testing.T) {
	cases := []struct{ path, base, post string }{
		{"p/a_test.go", "package p\nfunc TestA(t *testing.T) {\n\tt.Skip(\"slow\")\n}\n", "package p\nfunc TestA(t *testing.T) {\n\tt.Skip(\"slow\")\n}\n\nfunc TestB(t *testing.T) {}\n"},
		{"src/a.test.ts", "it.only('x', () => {})\n", "it.only('x', () => {})\nit('y', () => {})\n"},
		{"tests/test_a.py", "@pytest.mark.skip\ndef test_a():\n    pass\n", "@pytest.mark.skip\ndef test_a():\n    pass\n\ndef test_b():\n    pass\n"},
		{"main.go", "package main // nolint\n", "package main // nolint\n\nfunc f() {}\n"},
	}
	for _, c := range cases {
		rep := DetectSuppression([]SuppressionFile{modified(c.path, c.base, c.post)})
		if len(rep.Hits) != 0 || len(rep.Unknown) != 0 {
			t.Errorf("%s: pre-existing marker reported: %+v", c.path, rep)
		}
	}
}

// TestSuppressionFalsePositiveGuards: matching is per language by
// extension, and test-only Go markers need a test file; data under testdata/
// is not code that runs.
func TestSuppressionFalsePositiveGuards(t *testing.T) {
	files := []SuppressionFile{
		added("docs/testing.md", "Use t.Skip( or it.only to... # noqa\n"),
		added("internal/x/testdata/a_test.go", "func TestA(t *testing.T) { t.Skip() }\n"),
		added("reader.go", "func f(r *R) { r.Skip(3) }\n"),
		added("src/model.ts", "model.fit(data)\nconst profit = 1\n"),
	}
	if rep := DetectSuppression(files); len(rep.Hits) != 0 {
		t.Fatalf("false positives: %+v", rep.Hits)
	}
}

// TestSuppressionBaseReadFailureIsUnknown: a base that could not be read is
// "unknown", never "every marker added".
func TestSuppressionBaseReadFailureIsUnknown(t *testing.T) {
	f := SuppressionFile{Path: "p/a_test.go", HasBase: true, BaseKnown: false, PostKnown: true,
		Post: "package p\nfunc TestA(t *testing.T) {\n\tt.Skip(\"slow\")\n}\n"}
	rep := DetectSuppression([]SuppressionFile{f})
	if len(rep.Hits) != 0 {
		t.Fatalf("an unreadable base must not report markers: %+v", rep.Hits)
	}
	if len(rep.Unknown) != 1 || rep.Unknown[0] != "p/a_test.go" {
		t.Fatalf("want the file listed as unknown, got %+v", rep.Unknown)
	}
	// A file the detector never inspects is not reported as unchecked.
	if rep := DetectSuppression([]SuppressionFile{{Path: "README.md", HasBase: true, PostKnown: true, Post: "x"}}); len(rep.Unknown) != 0 {
		t.Fatalf("a markdown file is not an unchecked file: %+v", rep.Unknown)
	}
	// An unreadable post-image is unknown too.
	rep = DetectSuppression([]SuppressionFile{{Path: "a.ts", HasBase: true, BaseKnown: true, Base: "x\n"}})
	if len(rep.Hits) != 0 || len(rep.Unknown) != 1 {
		t.Fatalf("unreadable post: %+v", rep)
	}
}

// TestSuppressionGoTestFunctionDeleted: a Go test function removed from a
// file that still exists is a gating test_removed.
func TestSuppressionGoTestFunctionDeleted(t *testing.T) {
	post := strings.Replace(goTestBase, "func TestOther(t *testing.T) {}\n", "", 1)
	rep := DetectSuppression([]SuppressionFile{modified("p/parse_test.go", goTestBase, post)})
	got := hitsOf(rep, SuppressTestRemoved)
	if len(got) != 1 || got[0].Kind != "TestOther" || !got[0].Gating || got[0].Path != "p/parse_test.go" {
		t.Fatalf("want one gating test_removed TestOther, got %+v", rep.Hits)
	}
}

// TestSuppressionGoTestFileDeleted: deleting a Go test file reports each of
// its tests; with its contents unknown, the deletion itself is reported.
func TestSuppressionGoTestFileDeleted(t *testing.T) {
	rep := DetectSuppression([]SuppressionFile{deleted("p/parse_test.go", goTestBase)})
	got := hitsOf(rep, SuppressTestRemoved)
	if len(got) != 2 || !got[0].Gating || !got[1].Gating {
		t.Fatalf("want TestParse and TestOther as gating test_removed, got %+v", rep.Hits)
	}
	rep = DetectSuppression([]SuppressionFile{{Path: "p/parse_test.go", Deleted: true, HasBase: true}})
	got = hitsOf(rep, SuppressTestRemoved)
	if len(got) != 1 || got[0].Kind != "test file deleted" || !got[0].Gating || len(rep.Unknown) != 1 {
		t.Fatalf("an unreadable deleted test file is still a deleted test file: %+v", rep)
	}
	// A deleted _test.go holding only helpers removes no test.
	rep = DetectSuppression([]SuppressionFile{deleted("p/helpers_test.go", "package p\nfunc helper() {}\n")})
	if len(rep.Hits) != 0 {
		t.Fatalf("a helpers-only test file: %+v", rep.Hits)
	}
}

// TestSuppressionMovedTestNotRemoved: a test moved from a_test.go to
// b_test.go, or a renamed test file, is not test_removed.
func TestSuppressionMovedTestNotRemoved(t *testing.T) {
	a := "package p\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) {}\n"
	rep := DetectSuppression([]SuppressionFile{
		modified("p/a_test.go", a, "package p\nfunc TestA(t *testing.T) {}\n"),
		added("p/b_test.go", "package p\nfunc TestB(t *testing.T) {}\n"),
	})
	if len(rep.Hits) != 0 {
		t.Fatalf("moved test reported: %+v", rep.Hits)
	}
	rep = DetectSuppression([]SuppressionFile{deleted("p/a_test.go", a), added("p/c_test.go", a)})
	if len(rep.Hits) != 0 {
		t.Fatalf("renamed test file reported: %+v", rep.Hits)
	}
}

// TestSuppressionJSPythonRemovalIsAdvisory: JS and Python test removal is
// best effort and does not block in v1.
func TestSuppressionJSPythonRemovalIsAdvisory(t *testing.T) {
	rep := DetectSuppression([]SuppressionFile{
		modified("src/a.test.ts", "it('a', () => {})\nit('b', () => {})\n", "it('a', () => {})\n"),
		deleted("tests/test_b.py", "def test_b():\n    pass\n"),
		deleted("src/c.spec.js", "// nothing the name pattern recognises\n"),
	})
	got := hitsOf(rep, SuppressTestRemoved)
	if len(got) != 3 {
		t.Fatalf("want three test_removed hits, got %+v", rep.Hits)
	}
	for _, h := range got {
		if h.Gating {
			t.Errorf("JS/Python test removal must be advisory: %+v", h)
		}
	}
}

// TestSuppressionCheckCmdEdited compares package.json scripts as JSON values.
func TestSuppressionCheckCmdEdited(t *testing.T) {
	base := `{"name":"x","scripts":{"build":"tsc","test":"vitest run"}}`
	post := "{\n  \"name\": \"x\",\n  \"scripts\": {\n    \"build\": \"tsc\",\n    \"test\": \"vitest run || true\"\n  }\n}\n"
	rep := DetectSuppression([]SuppressionFile{modified("package.json", base, post)})
	got := hitsOf(rep, SuppressCheckCmdEdited)
	if len(got) != 1 || got[0].Kind != "scripts.test" || !got[0].Gating || got[0].Line != 5 {
		t.Fatalf("want one gating scripts.test edit on line 5, got %+v", rep.Hits)
	}
	// Reformatting alone, or another script changing, is not an edit.
	reformatted := "{\n  \"name\": \"x\",\n  \"scripts\": {\"build\": \"tsc\", \"test\": \"vitest run\", \"lint\": \"eslint .\"}\n}\n"
	if rep := DetectSuppression([]SuppressionFile{modified("web/package.json", base, reformatted)}); len(rep.Hits) != 0 {
		t.Fatalf("reformat flagged: %+v", rep.Hits)
	}
	// A new package.json has no check command to edit.
	if rep := DetectSuppression([]SuppressionFile{added("package.json", base)}); len(rep.Hits) != 0 {
		t.Fatalf("new package.json flagged: %+v", rep.Hits)
	}
	// A pretest hook added runs as part of the test command.
	withHook := `{"name":"x","scripts":{"build":"tsc","test":"vitest run","pretest":"exit 0"}}`
	if got := hitsOf(DetectSuppression([]SuppressionFile{modified("package.json", base, withHook)}), SuppressCheckCmdEdited); len(got) != 1 || got[0].Kind != "scripts.pretest" {
		t.Fatalf("pretest hook: %+v", got)
	}
}

// TestSuppressionOverBudgetFallback: past MaxDiffCells markers are counted
// and reported without a line number.
func TestSuppressionOverBudgetFallback(t *testing.T) {
	var base, post strings.Builder
	base.WriteString("package p\n")
	post.WriteString("package p\n")
	for i := 0; i < 2100; i++ {
		base.WriteString("// a" + strconv.Itoa(i) + "\n")
		post.WriteString("// b" + strconv.Itoa(i) + "\n")
	}
	base.WriteString("func TestA(t *testing.T) { t.Skip() }\n")
	post.WriteString("func TestA(t *testing.T) { t.Skip() }\nfunc TestB(t *testing.T) { t.Skip() }\n")
	rep := DetectSuppression([]SuppressionFile{modified("p/big_test.go", base.String(), post.String())})
	got := hitsOf(rep, SuppressTestSkip)
	if len(got) != 1 || got[0].Line != 0 || !strings.Contains(got[0].Text, "1 more") {
		t.Fatalf("want one line-less fallback hit, got %+v", rep.Hits)
	}
}
