package workflow

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// VerifyTestMissing is the category of the advisory plan finding raised when a
// requirement's verify command runs a named test that nothing in the plan or
// the repository provides.
const VerifyTestMissing = "verify_test_missing"

var (
	// runFlag captures the argument of a `-run` (or `-run=`) flag.
	runFlag = regexp.MustCompile(`-run[= ]\s*('[^']*'|"[^"]*"|[^\s;&|]+)`)
	// goTestFunc matches a Go test, example or fuzz function declaration.
	goTestFunc = regexp.MustCompile(`(?m)^func\s+((?:Test|Example|Fuzz)\w*)\s*\(`)
)

const (
	testScanMaxFiles = 5000
	testScanMaxBytes = 1 << 20
)

// runPatterns returns the `-run` patterns of a verify command, one compiled
// regexp per pattern. A pattern that is not a valid regexp is skipped: this
// check is advisory and must never be wrong about something it cannot read.
func runPatterns(cmd string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, m := range runFlag.FindAllStringSubmatch(cmd, -1) {
		raw := strings.Trim(m[1], `'"`)
		if raw == "" {
			continue
		}
		// go test splits -run on unbracketed slashes: only the first element
		// names the top-level test.
		if i := strings.Index(raw, "/"); i > 0 {
			raw = raw[:i]
		}
		if re, err := regexp.Compile(raw); err == nil {
			out = append(out, re)
		}
	}
	return out
}

// repoTestNames lists the Go test function names declared under root, capped
// in files and bytes read.
func repoTestNames(root string) []string {
	if root == "" {
		return nil
	}
	var names []string
	files := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".idea":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		if files++; files > testScanMaxFiles {
			return filepath.SkipAll
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		buf := make([]byte, testScanMaxBytes)
		n, _ := f.Read(buf)
		for _, m := range goTestFunc.FindAllSubmatch(buf[:n], -1) {
			names = append(names, string(m[1]))
		}
		return nil
	})
	return names
}

// tasksMentionTests reports whether any task's title or statement mentions
// tests in general or one of the names a pattern is looking for.
func tasksMentionTests(tasks []domain.Task, patterns []*regexp.Regexp) bool {
	for _, t := range tasks {
		text := strings.ToLower(t.Title + " " + t.Statement)
		if strings.Contains(text, "test") {
			return true
		}
		for _, re := range patterns {
			// A pattern like ^TestReverse$ names TestReverse; look for the
			// literal words in it.
			for _, w := range regexp.MustCompile(`[A-Za-z][A-Za-z0-9_]{3,}`).FindAllString(re.String(), -1) {
				if strings.Contains(text, strings.ToLower(w)) {
					return true
				}
			}
		}
	}
	return false
}

// verifyTestFindings is the advisory plan check: a requirement's verify command
// runs `-run <pattern>`, no test in the repository matches the pattern, and no
// task implementing the requirement mentions tests or the test's name, so
// nothing in the plan will create the test and the command can only fail.
// Advisory only: a pattern can match a test a task will name differently, so a
// person decides.
func verifyTestFindings(repoRoot string, reqs []domain.Requirement, implementers map[string][]domain.Task) []domain.Finding {
	var names []string
	scanned := false
	var out []domain.Finding
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved || r.SupersededBy != "" {
			continue
		}
		tasks := implementers[r.ID]
		if len(tasks) == 0 {
			continue // "has no implementing task" already says so
		}
		for i, ac := range r.AcceptanceCriteria {
			if !ac.MachineCheckable() {
				continue
			}
			patterns := runPatterns(ac.Verify)
			if len(patterns) == 0 {
				continue
			}
			if !scanned {
				names, scanned = repoTestNames(repoRoot), true
			}
			if anyPatternMatches(patterns, names) || tasksMentionTests(tasks, patterns) {
				continue
			}
			out = append(out, domain.Finding{
				Severity: domain.SeverityLow, Confidence: domain.ConfidenceMedium,
				Category: VerifyTestMissing, Advisory: true,
				Finding:        fmt.Sprintf("%s criterion %d runs a test nothing in the plan creates", r.Code, i+1),
				Evidence:       "verify: " + ac.Verify,
				Impact:         "no test in the repository matches the -run pattern and no task implementing " + r.Code + " mentions tests, so the command can only fail",
				Recommendation: "make a task that implements " + r.Code + " create the test, or change the verify command",
				Note:           "heuristic: a regexp match against Go test names and a keyword match against task text",
			})
		}
	}
	return out
}

func anyPatternMatches(patterns []*regexp.Regexp, names []string) bool {
	for _, re := range patterns {
		for _, n := range names {
			if re.MatchString(n) {
				return true
			}
		}
	}
	return false
}
