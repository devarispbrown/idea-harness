package workflow

import (
	"strings"
	"testing"
)

// Security review of the code-shape check: only Go was compared without its
// comments, so a comment edit to a JS or Python test counted as a fix.
func TestStripCommentsKeepsCodeAndStrings(t *testing.T) {
	for _, tc := range []struct{ file, a, b string }{
		{"x.test.ts", "expect(got).toBe(got)\n", "// the check\nexpect(got).toBe(got) /* same */\n"},
		{"test_x.py", "assert got == got\n", "# the check\nassert got == got  # same\n"},
		{"x.test.js", "f([1, 2])\n", "f([\n  1,\n  2,\n])\n"},
		{"x_spec.lua", "assert(got == got)\n", "-- the check\nassert(got == got) -- same\n"},
		{"XTest.groovy", "assert got == got\n", "// the check\nassert got == got\n"},
		{"x.t", "ok($got == $got);\n", "# the check\nok($got == $got);\n"},
	} {
		norm := func(s string) string {
			return layoutFree(stripComments(s, commentStyleFor(tc.file)))
		}
		if norm(tc.a) != norm(tc.b) {
			t.Errorf("%s: %q and %q differ after stripping: %q vs %q", tc.file, tc.a, tc.b, norm(tc.a), norm(tc.b))
		}
	}
	// A comment marker inside a string is code.
	if got := stripComments(`url = "http://x" # c`, "hash"); !strings.Contains(got, `"http://x"`) || strings.Contains(got, "# c") {
		t.Fatalf("hash: %q", got)
	}
	if got := stripComments(`s = "a // b"; // c`, "c"); !strings.Contains(got, `"a // b"`) || strings.Contains(got, "// c") {
		t.Fatalf("c: %q", got)
	}
	// A code change is still a change.
	if stripComments("assert got == want\n", "hash") == stripComments("assert got == got\n", "hash") {
		t.Fatal("a code edit was stripped")
	}
}
