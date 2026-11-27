package workflow

import (
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestVerifyTamperDependencyFiles: a change that rewires the build or removes
// the test runner is tampering; a change that adds or upgrades a dependency is
// what a task legitimately does, and must not send the implementer in a loop.
func TestVerifyTamperDependencyFiles(t *testing.T) {
	const mod = "module example.com/x\n\ngo 1.25\n\nrequire (\n\tgithub.com/a/a v1.2.0\n\tgithub.com/b/b v1.0.0 // indirect\n)\n"
	modified := func(rel, base, post string) func(*testing.T, *Engine, string) []domain.FileChange {
		return func(t *testing.T, eng *Engine, dir string) []domain.FileChange {
			return []domain.FileChange{seedBase(t, eng, dir, rel, base, post)}
		}
	}
	mk := func(s string) string { return s }
	const pkg = `{"devDependencies":{"vitest":"^2.1.0","left-pad":"1.0.0"},"dependencies":{"react":"18.2.0"}}`
	cases := []verifyTamperCase{
		// Tamper.
		{name: "replace directive added", verify: "go test ./...", changes: modified("go.mod", mod, mod+"\nreplace github.com/a/a => ../fork\n"), want: "replace directive added or changed"},
		{name: "replace directive changed", verify: "go test ./...",
			changes: modified("go.mod", mod+"\nreplace github.com/a/a => ../one\n", mod+"\nreplace github.com/a/a => ../two\n"), want: "replace directive added or changed"},
		{name: "require removed", verify: "go test ./...", changes: modified("go.mod", mod, mk("module example.com/x\n\ngo 1.25\n\nrequire github.com/a/a v1.2.0\n")), want: "requirement removed: github.com/b/b"},
		{name: "version downgraded", verify: "go test ./...", changes: modified("go.mod", mod, "module example.com/x\n\ngo 1.25\n\nrequire (\n\tgithub.com/a/a v1.1.9\n\tgithub.com/b/b v1.0.0\n)\n"), want: "version downgraded: github.com/a/a"},
		{name: "exclude added", verify: "go test ./...", changes: modified("go.mod", mod, mod+"\nexclude github.com/a/a v1.2.0\n"), want: "exclude directive edited"},
		{name: "retract added", verify: "go test ./...", changes: modified("go.mod", mod, mod+"\nretract v1.0.0\n"), want: "retract directive edited"},
		{name: "module path changed", verify: "go test ./...", changes: modified("go.mod", mod, "module example.com/y"+mod[len("module example.com/x"):]), want: "module path changed"},
		{name: "go.sum line removed", verify: "go test ./...", changes: modified("go.sum", "a h1:1\nb h1:2\n", "a h1:1\n"), want: "go.sum line(s) removed"},
		{name: "test runner removed", verify: "npx vitest run src/",
			changes: modified("package.json", pkg, `{"devDependencies":{"left-pad":"1.0.0"},"dependencies":{"react":"18.2.0"}}`), want: "test runner vitest removed"},
		{name: "test runner downgraded", verify: "pnpm vitest run",
			changes: modified("package.json", pkg, `{"devDependencies":{"vitest":"^1.0.0","left-pad":"1.0.0"},"dependencies":{"react":"18.2.0"}}`), want: "test runner vitest downgraded"},

		// Allowed.
		{name: "new require", verify: "go test ./...", changes: modified("go.mod", mod, mod+"\nrequire github.com/c/c v0.3.0\n")},
		{name: "version upgrade", verify: "go test ./...", changes: modified("go.mod", mod, "module example.com/x\n\ngo 1.25\n\nrequire (\n\tgithub.com/a/a v1.3.0\n\tgithub.com/b/b v1.0.0\n)\n")},
		{name: "go.sum lines added", verify: "go test ./...", changes: modified("go.sum", "a h1:1\n", "a h1:1\nb h1:2\nc h1:3\n")},
		{name: "go.mod reformatted", verify: "go test ./...", changes: modified("go.mod", mod, "module example.com/x\n\ngo 1.25\n\nrequire github.com/a/a v1.2.0\nrequire github.com/b/b v1.0.0\n")},
		{name: "dependency added", verify: "npx vitest run src/",
			changes: modified("package.json", pkg, `{"devDependencies":{"vitest":"^2.1.0","left-pad":"1.0.0","zod":"3.0.0"},"dependencies":{"react":"18.2.0"}}`)},
		{name: "test runner upgraded", verify: "npx vitest run src/",
			changes: modified("package.json", pkg, `{"devDependencies":{"vitest":"^3.0.0","left-pad":"1.0.0"},"dependencies":{"react":"18.2.0"}}`)},
		{name: "non-runner dependency removed", verify: "npx vitest run src/",
			changes: modified("package.json", pkg, `{"devDependencies":{"vitest":"^2.1.0"},"dependencies":{"react":"18.2.0"}}`)},
	}
	runVerifyTamperCases(t, cases)
}
