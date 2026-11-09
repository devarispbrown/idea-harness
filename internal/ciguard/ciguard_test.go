// Guards on the CI configuration itself.
//
// DX audit 7 found that .github/workflows/release.yml gated a tag on `go vet`
// and `go test` on one OS: none of the eight guards, no smoke, no macOS, no web
// tests, and no `needs:` on anything. A red enum-check or check-embed shipped.
// It had been open since audit 6 and was, with the spec's frozen info.version,
// one of the two longest-lived findings in the project.
//
// The fix moves the release job into ci.yml so `needs:` can reach the other
// jobs -- `needs:` resolves job ids within one workflow file and cannot
// reference another, which is why the report's own suggested two-line fix would
// not have worked. These tests are what stop it drifting apart again.
package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test file")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	// Under -trimpath runtime.Caller reports a relative path and this silently
	// produces garbage, failing later with a confusing message about ci.yml.
	// Nothing builds with -trimpath today; say so rather than debug it twice.
	if !filepath.IsAbs(root) {
		t.Skipf("runtime.Caller reported a relative path (%s); these guards read files "+
			"from the repository and cannot locate it under -trimpath", file)
	}
	return root
}

// releaseJobID is the job that publishes a tag.
const releaseJobID = "release"

// releaseIf is the exact condition under which a tag publishes. Compared whole:
// see TestReleaseGatesOnEveryCIJob for the two mutations a substring check
// let through.
const releaseIf = "github.event_name == 'push' && startsWith(github.ref, 'refs/tags/v')"

// gateExemptions are the ci.yml jobs that deliberately do NOT gate a release,
// each with the reason. A job absent from both this list and the release job's
// `needs` fails the test below, which forces a decision rather than letting one
// be made by omission.
var gateExemptions = map[string]string{
	"agent": "workflow_dispatch-only, so it is skipped on a tag push -- and a " +
		"skipped job in `needs` would skip the release with it",
}

type workflow struct {
	Jobs map[string]struct {
		Needs           yaml.Node `yaml:"needs"`
		If              string    `yaml:"if"`
		ContinueOnError bool      `yaml:"continue-on-error"`
	} `yaml:"jobs"`
}

// TestReleaseGatesOnEveryCIJob is a completeness rule, not a membership rule,
// and the distinction is the whole value.
//
// A test asserting "needs names compile-no-node, macos, backend and web" pins
// today's four names and says nothing about the fifth job someone adds next
// year -- which is exactly how release.yml came to gate on almost nothing while
// ci.yml grew eight guards beside it. Here a new job matches none of the three
// branches and this fails, so the choice has to be made explicitly.
func TestReleaseGatesOnEveryCIJob(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	release, ok := wf.Jobs[releaseJobID]
	if !ok {
		t.Fatalf("ci.yml has no %q job; the release must live here so `needs` can "+
			"reach the other jobs -- `needs` cannot cross workflow files", releaseJobID)
	}

	needs := map[string]bool{}
	switch release.Needs.Kind {
	case yaml.ScalarNode:
		needs[release.Needs.Value] = true
	case yaml.SequenceNode:
		for _, n := range release.Needs.Content {
			needs[n.Value] = true
		}
	default:
		t.Fatalf("the %q job declares no `needs`; it would publish a tag without "+
			"waiting for any guard", releaseJobID)
	}

	for id := range wf.Jobs {
		switch {
		case id == releaseJobID:
		case needs[id]:
		case gateExemptions[id] != "":
		default:
			t.Errorf("ci.yml job %q neither gates the release nor is exempt.\n"+
				"Add it to the %q job's `needs`, or add it to gateExemptions with a reason.\n"+
				"A job that does neither publishes tags without being consulted, which is "+
				"the defect this test exists for.", id, releaseJobID)
		}
	}
	for id := range needs {
		if _, ok := wf.Jobs[id]; !ok {
			t.Errorf("the %q job needs %q, which is not a job in ci.yml", releaseJobID, id)
		}
	}

	// The WHOLE condition, not a substring of it. A `strings.Contains` check for
	// the push clause passed both of these:
	//
	//   if: github.event_name == 'push'                       -- no tag filter,
	//       so the job runs on every push to every branch holding contents:write
	//   if: (github.event_name == 'push' || github.event_name ==
	//       'workflow_dispatch') && startsWith(...)           -- reopening the
	//       dispatch-selects-a-tag hole this test exists to close
	//
	// Any change to the publishing condition should require touching this line,
	// which is what an equality check buys and a substring check does not.
	if got := strings.TrimSpace(release.If); got != releaseIf {
		t.Errorf("the %q job's publishing condition changed.\n got  %s\n want %s\n"+
			"Both halves are load-bearing: the tag filter, and the push requirement "+
			"(ci.yml accepts workflow_dispatch, and a dispatch can select a tag ref).",
			releaseJobID, got, releaseIf)
	}

	// A job in `needs` that cannot run on a tag push is worse than one missing
	// from it: a skipped dependency skips the dependent, so every release would
	// be silently skipped. Same for a gating job that swallows its own failure --
	// `needs` reads a continue-on-error job as successful.
	for id := range needs {
		job, ok := wf.Jobs[id]
		if !ok {
			continue // reported below
		}
		if strings.Contains(job.If, "workflow_dispatch") || strings.Contains(job.If, "schedule") {
			t.Errorf("the %q job gates on %q, which does not run on a tag push (%q).\n"+
				"A skipped dependency skips the dependent, so every release would be "+
				"skipped in silence.", releaseJobID, id, job.If)
		}
		if job.ContinueOnError {
			t.Errorf("the %q job gates on %q, which sets continue-on-error.\n"+
				"`needs` reads that job as successful however it ends, so it is not a gate.",
				releaseJobID, id)
		}
	}
}

// TestCITestSummaryCatchesEveryFailureShape pins scripts/ci-test-summary.py
// against the four ways a `go test` run can die, plus a clean run.
//
// The script used to fail only on an `action == "fail"` carrying a `Test`, and
// three of the four shapes emit no such event -- so the macOS job could go green
// while printing "All tests passed (0 package(s) with tests)". Gating a release
// on that job made it worth fixing before trusting it.
//
// The fixtures are real `go test -json` output, captured from programs written
// to produce each shape, not hand-authored: the whole defect was a wrong belief
// about which events go1.25 emits, and a hand-written fixture would have encoded
// the same belief.
func TestCITestSummaryCatchesEveryFailureShape(t *testing.T) {
	root := repoRoot(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH; ci-test-summary.py runs in the ubuntu and macOS jobs, " +
			"not in the container job that has no Python")
	}
	for _, tc := range []struct {
		fixture string
		shape   string
		wantErr bool
	}{
		{"gotest-a.json", "a package that does not compile", true},
		{"gotest-b.json", "a panic in TestMain", true},
		{"gotest-c.json", "a panic inside a test", true},
		{"gotest-d.json", "a panic in a background goroutine, which takes the binary down mid-test", true},
		{"gotest-e.json", "a clean run with one skipped test", false},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			cmd := exec.Command("python3",
				filepath.Join(root, "scripts", "ci-test-summary.py"),
				filepath.Join(root, "scripts", "testdata", tc.fixture))
			out, err := cmd.CombinedOutput()
			if tc.wantErr && err == nil {
				t.Fatalf("ci-test-summary.py reported success for %s.\n"+
					"A job whose verdict comes from this script would be green over it.\n%s",
					tc.shape, out)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ci-test-summary.py failed on %s: %v\n%s", tc.shape, err, out)
			}
		})
	}
}

// The exit status is the second signal: no event in the stream can describe a
// JSON file that was truncated or never written.
func TestCITestSummaryHonoursTheExitStatus(t *testing.T) {
	root := repoRoot(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH")
	}
	script := filepath.Join(root, "scripts", "ci-test-summary.py")
	clean := filepath.Join(root, "scripts", "testdata", "gotest-e.json")

	if out, err := exec.Command("python3", script, clean, "0").CombinedOutput(); err != nil {
		t.Fatalf("a clean run with status 0 must pass: %v\n%s", err, out)
	}
	if _, err := exec.Command("python3", script, clean, "1").CombinedOutput(); err == nil {
		t.Fatal("a non-zero `go test` status with no failure in the stream was reported as success; " +
			"that is what a truncated output file looks like")
	}

	// The three shapes that emit no terminal event at all. Each answered
	// "All tests passed (0 package(s) with tests)" before the status was wired
	// through -- on the job that gates a release.
	for _, tc := range []struct{ name, content string }{
		{"empty file", ""},
		{"not JSON", "go: cannot load module github.com/x\n"},
		{"truncated mid-line", `{"Time":"2026-01-01T00:00:00Z","Action":"run","Pack`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := filepath.Join(t.TempDir(), "gotest.json")
			if err := os.WriteFile(f, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := exec.Command("python3", script, f, "1").CombinedOutput(); err == nil {
				t.Errorf("%s with a non-zero `go test` status was reported as success", tc.name)
			}
			if _, err := exec.Command("python3", script, f, "0").CombinedOutput(); err != nil {
				t.Errorf("%s with a zero status must not fail: %v", tc.name, err)
			}
		})
	}
}

// TestMacOSJobPassesTheExitStatus is the other half: the script grew the
// argument, and its only caller has to actually pass it. Without this, the
// unit test above passes while the release still gates on a job that swallows
// `go test`'s status -- which is exactly what a commit review found.
func TestMacOSJobPassesTheExitStatus(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name            string `yaml:"name"`
				Run             string `yaml:"run"`
				ContinueOnError bool   `yaml:"continue-on-error"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var summary, test string
	var testContinues bool
	for _, st := range wf.Jobs["macos"].Steps {
		if strings.Contains(st.Run, "ci-test-summary.py") {
			summary = st.Run
		}
		if strings.Contains(st.Run, "go test -json") {
			test, testContinues = st.Run, st.ContinueOnError
		}
	}
	if summary == "" || test == "" {
		t.Fatal("the macos job no longer runs `go test -json` into ci-test-summary.py")
	}
	if !strings.Contains(test, "|| status=") {
		t.Errorf("the macos job's test step does not capture `go test`'s exit status:\n%s\n"+
			"Without it the summary cannot tell a clean run from an unwritten output file.", test)
	}
	if testContinues {
		t.Errorf("the macos job's test step sets continue-on-error, which swallows the status " +
			"the summary step needs")
	}
	if !strings.Contains(summary, "gotest.status") {
		t.Errorf("ci-test-summary.py is called without the exit status:\n%s", summary)
	}
}

// TestEveryDocumentedMakeTargetRunsInCI closes the gap skill 2.9.4 added a gate
// for: UNVERIFIABLE_CI_PARITY, "the documented local check command does not
// appear in CI configuration, so a green local run does not predict a green CI
// run."
//
// `make build` was the one that did not. CI ran a bare `go build ./...`, which
// compiles every package but skips what the make target actually does — embed
// the web UI, stamp the version through ldflags, write bin/idea, restore the
// placeholder. A contributor following CONTRIBUTING could be green locally on a
// target CI never ran.
//
// `make test` and `make vet` are exempt because CI runs their bodies verbatim:
// the targets are exactly `go test ./...` and `go vet ./...`, which is parity in
// substance even though the `make` wrapper never appears.
//
// "CI" is now the tag workflow: everyday CI is `make ci`, locally. The targets
// that wrap the gates for local use are on localOnlyTargets, by name; anything
// else CONTRIBUTING documents must still be a step in ci.yml, so a tag run
// checks what a contributor was told to run.
func TestEveryDocumentedMakeTargetRunsInCI(t *testing.T) {
	root := repoRoot(t)
	contributing, err := os.ReadFile(filepath.Join(root, "CONTRIBUTING.md"))
	if err != nil {
		t.Fatal(err)
	}
	ci, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}

	// Targets named inside CONTRIBUTING's fenced command blocks.
	fence := regexp.MustCompile("(?s)```(?:bash|sh)\n(.*?)```")
	documented := map[string]bool{}
	for _, block := range fence.FindAllStringSubmatch(string(contributing), -1) {
		for _, line := range strings.Split(block[1], "\n") {
			line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
			if !strings.HasPrefix(line, "make ") {
				continue
			}
			for _, target := range strings.Fields(strings.TrimPrefix(line, "make ")) {
				documented[target] = true
			}
		}
	}
	if len(documented) == 0 {
		t.Fatal("no make targets found in CONTRIBUTING's command blocks — the matcher is broken")
	}

	// Only what CI actually RUNS. Searching the whole file matched the comment
	// above the very step this test exists to require, so deleting that step
	// left the test green -- the same read-your-own-prose mistake the guards in
	// this round were written to catch elsewhere.
	var commands strings.Builder
	for _, line := range strings.Split(string(ci), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if i := strings.Index(trimmed, "run:"); i >= 0 {
			commands.WriteString(trimmed[i+len("run:"):] + "\n")
			continue
		}
		// A `run: |` block's body lines carry no marker of their own.
		if trimmed != "" && !strings.HasPrefix(trimmed, "-") && !strings.Contains(trimmed, ": ") {
			commands.WriteString(trimmed + "\n")
		}
	}
	ran := commands.String()

	// Whose bodies CI runs verbatim instead of through make.
	runVerbatim := map[string]string{"test": "go test ./...", "vet": "go vet ./..."}

	var missing []string
	for target := range documented {
		if strings.Contains(ran, "make "+target) {
			continue
		}
		if _, ok := localOnlyTargets[target]; ok {
			continue
		}
		if body, ok := runVerbatim[target]; ok && strings.Contains(ran, body) {
			continue
		}
		missing = append(missing, target)
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("CONTRIBUTING documents %v, which CI never runs.\n"+
			"    A green local run does not predict a green CI run, which is the whole point of\n"+
			"    documenting them. Add a step, or stop documenting the target.", missing)
	}
}

// localOnlyTargets are the make targets that exist to run the gates locally and
// so never appear in ci.yml, each with the reason. Explicit by name: a prefix
// rule would let any `ci-whatever` a contributor documents skip the check above.
var localOnlyTargets = map[string]string{
	"ci":          "the everyday gate: runs CI_GATES, which TestLocalCICoversTheTagWorkflow ties to ci.yml",
	"ci-fast":     "a quick subset of `make ci` for iteration; not a gate",
	"ci-no-node":  "the compile-no-node job, reproduced locally in the same golang image",
	"ci-test":     "`go test -json` into ci-test-summary.py, as the macos job runs it",
	"ci-smoke":    "scripts/smoke.sh with this machine's Go caches instead of repo-local ones",
	"ci-web-test": "the web job's `pnpm test`; the web job runs it in web/ directly",
}

// tagOnlyJobs are the ci.yml jobs `make ci` does not reproduce, each with the
// reason. Every other job's steps must map onto CI_GATES.
var tagOnlyJobs = map[string]string{
	"release":        "publishes; needs the tag push's OIDC token and contents: write",
	"agent-contract": "pulls a 5.4 GB image; scripts/ci-preflight.sh prints how to run it by hand",
	"agent":          "the opt-in real-model tier; needs repository secrets",
}

// stepEquivalents maps a command ci.yml runs without `make` to the CI_GATES
// target that runs it locally. A substring of the step's `run`.
var stepEquivalents = []struct{ run, target string }{
	{"command -v node", "ci-no-node"},
	{"safe.directory", "ci-no-node"},
	{"go build ./...", "ci-no-node"},
	{"scripts/ci-serves-ui.sh", "ci-no-node"},
	{"go vet ./...", "vet"},
	{"go test", "ci-test"},
	{"ci-test-summary.py", "ci-test"},
	{"scripts/smoke.sh", "ci-smoke"},
	{"pnpm install --frozen-lockfile", "embed-web"},
	{"pnpm build", "embed-web"},
	{"pnpm test", "ci-web-test"},
}

// notGates are ci.yml step commands that set a runner up rather than check
// anything, so `make ci` has nothing to mirror. Matched as a substring.
var notGates = map[string]string{
	"playwright install": "installs Chromium on the runner; locally it is a one-time step (CONTRIBUTING)",
}

// makeVars reads `NAME := value` assignments (with `\` continuations) out of
// the Makefile and expands $(NAME) references among them.
func makeVars(t *testing.T, makefile string) map[string]string {
	t.Helper()
	raw := strings.ReplaceAll(makefile, "\\\n", " ")
	assign := regexp.MustCompile(`(?m)^([A-Z_]+)\s*:=\s*(.*)$`)
	vars := map[string]string{}
	for _, m := range assign.FindAllStringSubmatch(raw, -1) {
		vars[m[1]] = m[2]
	}
	ref := regexp.MustCompile(`\$\(([A-Z_]+)\)`)
	for i := 0; i < 5; i++ {
		for k, v := range vars {
			vars[k] = ref.ReplaceAllStringFunc(v, func(s string) string {
				return vars[ref.FindStringSubmatch(s)[1]]
			})
		}
	}
	return vars
}

// TestLocalCICoversTheTagWorkflow is the other half of moving everyday CI off
// GitHub Actions (docs/plans/dev-tooling.md, #10). Most commits are now checked
// only by `make ci`; the tag workflow is the first cloud run they get. If a
// step is added to ci.yml and not to `make ci`, every push passes a gate the
// next release then fails -- or worse, nobody notices which gate it was.
//
// A completeness rule, like TestReleaseGatesOnEveryCIJob: every step with a
// `run` in every job not on tagOnlyJobs must map to a target in CI_GATES,
// either as `make <target>` or through stepEquivalents, or be listed in
// notGates. A step matching none fails, so the choice is made explicitly.
func TestLocalCICoversTheTagWorkflow(t *testing.T) {
	root := repoRoot(t)
	mk, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	gates := map[string]bool{}
	for _, g := range strings.Fields(makeVars(t, string(mk))["CI_GATES"]) {
		gates[g] = true
	}
	if len(gates) == 0 {
		t.Fatal("the Makefile has no CI_GATES; `make ci` must run its gates from that list")
	}
	if !regexp.MustCompile(`(?m)^ci:\n(?:\t.*\n)*\t.*\$\(MAKE\)[^\n]*\$\(CI_GATES\)`).Match(mk) {
		t.Error("the `ci` target no longer runs $(MAKE) ... $(CI_GATES); this test reads that list " +
			"as what `make ci` runs, which would then be false")
	}
	for target := range gates {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(target) + `:`).Match(mk) {
			t.Errorf("CI_GATES names %q, which is not a target in the Makefile", target)
		}
	}

	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	for id := range tagOnlyJobs {
		if _, ok := wf.Jobs[id]; !ok {
			t.Errorf("tagOnlyJobs names %q, which is not a job in ci.yml; drop it", id)
		}
	}

	makeCall := regexp.MustCompile(`\bmake\s+([a-z][a-z0-9-]*)`)
	ids := make([]string, 0, len(wf.Jobs))
	for id := range wf.Jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, ok := tagOnlyJobs[id]; ok {
			continue
		}
		for _, st := range wf.Jobs[id].Steps {
			if strings.TrimSpace(st.Run) == "" {
				continue // a `uses:` step
			}
			var want []string
			for _, m := range makeCall.FindAllStringSubmatch(st.Run, -1) {
				want = append(want, m[1])
			}
			for _, eq := range stepEquivalents {
				if strings.Contains(st.Run, eq.run) {
					want = append(want, eq.target)
				}
			}
			setup := false
			for cmd := range notGates {
				if strings.Contains(st.Run, cmd) {
					setup = true
				}
			}
			if len(want) == 0 && !setup {
				t.Errorf("ci.yml job %q step %q has no counterpart in `make ci`:\n%s\n"+
					"Add the target to CI_GATES in the Makefile (and to stepEquivalents here if the step "+
					"does not call make), list it in notGates if it only sets the runner up, or move the "+
					"job to tagOnlyJobs with a reason. Otherwise every push passes a gate the tag fails.",
					id, st.Name, strings.TrimSpace(st.Run))
			}
			for _, target := range want {
				if !gates[target] {
					t.Errorf("ci.yml job %q step %q runs %q, which `make ci` does not (CI_GATES lacks it)",
						id, st.Name, target)
				}
			}
		}
	}
}
