// Package gotest parses the newline-delimited JSON event stream that
// `go test -json` (test2json) writes.
//
// It is shared by the evidence projection (per-test results) and the
// workflow's check feedback (the failing output), so neither imports the
// other. Nothing here infers a result from an "output" event's free text:
// only the Action field names what happened, so a line an agent's own test
// prints cannot forge a pass or a failure.
package gotest

import (
	"encoding/json"
	"strings"
)

// Event is one line of a test2json stream. Only the fields the harness reads
// are kept.
type Event struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
	// ImportPath names the package a Go 1.24+ "build-output" or "build-fail"
	// event belongs to, as "pkg [pkg.test]". Those events carry a build
	// failure's compiler output. Older toolchains (and GODEBUG=
	// gotestjsonbuildtext=1) print it as plain text on stderr instead, which
	// is not an event at all: see PlainLines.
	ImportPath string `json:"ImportPath"`
	// FailedBuild, on a package-level "fail", names the ImportPath whose
	// build failed.
	FailedBuild string `json:"FailedBuild"`
}

// Result is one test's outcome.
type Result struct {
	Package string
	Name    string
	Status  string // "passed" | "failed"
}

// parseLine decodes one line, or reports ok=false when it is not a
// test2json event with a recognized Action.
func parseLine(line string) (Event, bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return Event{}, false
	}
	var ev Event
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return Event{}, false
	}
	switch ev.Action {
	case "start", "run", "pause", "cont", "pass", "fail", "output", "skip", "bench", "build-output", "build-fail":
		return ev, true
	}
	return Event{}, false
}

// LooksLikeJSON reports whether output contains a `go test -json` event
// stream: some line is a JSON object naming a recognized test2json Action.
// It scans every line rather than requiring the first to be JSON, because
// the check evidence the harness stores always starts with human-readable
// header lines (the image, the exit code) before the stream begins.
// Requiring a recognized Action keeps an unrelated line that happens to
// contain a brace from matching.
func LooksLikeJSON(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		if _, ok := parseLine(line); ok {
			return true
		}
	}
	return false
}

// Events returns every recognized test2json event in output, in order.
// Lines that are not events (headers, a truncation marker, plain text) are
// skipped.
func Events(output string) []Event {
	var out []Event
	for _, line := range strings.Split(output, "\n") {
		if ev, ok := parseLine(line); ok {
			out = append(out, ev)
		}
	}
	return out
}

// PlainLines returns the lines of output that are not test2json events, in
// order, without blank lines: what `go test -json` printed as text. That is
// the compiler's output for a package that did not build on Go before 1.24,
// and "go: downloading" progress. The check evidence's own header lines are
// not part of the output it is given.
func PlainLines(output string) []string {
	var out []string
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if _, ok := parseLine(line); ok {
			continue
		}
		out = append(out, strings.TrimRight(line, "\r"))
	}
	return out
}

// Results parses a `go test -json` stream: only "pass"/"fail" events naming a
// specific Test count as a result (a package-level pass/fail with no Test, or
// any "run"/"output"/"start"/"pause"/"cont" event, is ignored). A test that
// appears more than once keeps its most severe outcome: a "failed"
// observation is sticky.
func Results(output string) []Result {
	type key struct{ pkg, name string }
	byKey := map[key]string{}
	order := make([]key, 0)
	for _, ev := range Events(output) {
		if ev.Test == "" {
			continue
		}
		var status string
		switch ev.Action {
		case "pass":
			status = "passed"
		case "fail":
			status = "failed"
		default:
			continue
		}
		k := key{ev.Package, ev.Test}
		prev, ok := byKey[k]
		if !ok {
			order = append(order, k)
			byKey[k] = status
			continue
		}
		if prev != "failed" && status == "failed" {
			byKey[k] = "failed"
		}
	}
	out := make([]Result, 0, len(order))
	for _, k := range order {
		out = append(out, Result{Package: k.pkg, Name: k.name, Status: byKey[k]})
	}
	return out
}
