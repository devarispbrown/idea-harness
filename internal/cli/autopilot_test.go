package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

const apStatusPath = "/api/v1/projects/{projectId}/initiatives/{id}/autopilot"

func apTestReport() map[string]any {
	zero := 0
	return map[string]any{
		"rounds": 3, "rounds_per_task": map[string]int{"TASK-1": 2}, "parked": []any{},
		"agent_minutes": 4.0, "spend_usd": 1.25, "agent_spend_measured": false, "unmeasured_agent_minutes": 4.0,
		"commits":    []map[string]any{{"task": "TASK-1", "change_set": "CHG-1", "sha": "abcdef0123456789"}},
		"max_rounds": 12, "max_minutes": 60, "branch": "idea/csv", "start_branch": "main",
		"requirements": []map[string]any{{
			"code": "REQ-1", "title": "Export invoices", "status": "needs_you",
			"criteria": []map[string]any{
				{"key": "r:0", "text": "file exists", "status": "pass", "command": "test -f hello.txt", "exit_code": &zero, "manual_reason": ""},
				{"key": "r:1", "text": "looks right in Safari", "status": "needs_you", "command": "", "exit_code": nil, "manual_reason": "needs a browser"},
			},
		}},
		"hotspots":    map[string]any{"suppression": []string{"CHG-1 suppression: adds //nolint"}, "tamper": []string{}, "protected_paths": []string{}, "test_count_delta": nil},
		"merge":       map[string]any{"merged": false, "skipped_reason": "autopilot.release_gate is on, so the release waits for approval", "merge_sha": ""},
		"inbox_count": 2, "demo": true, "commits_unsigned": true, "summary": "DEMO; 0 of 1 requirements verified",
	}
}

func apTestStatus(state string, driver bool, tasks []map[string]any) map[string]any {
	return map[string]any{
		"enabled": true, "driven": true, "state": state, "why": "why " + state, "driver_running": driver,
		"branch": "idea/csv", "start_branch": "main", "tasks": tasks,
		"merge":  map[string]any{"merged": false, "skipped_reason": "autopilot.release_gate is on, so the release waits for approval", "merge_sha": ""},
		"report": apTestReport(),
	}
}

// apMerged is a finished status whose release was merged.
func apMerged(st map[string]any) map[string]any {
	st["merge"] = map[string]any{"merged": true, "skipped_reason": "", "merge_sha": "0123456789abcdef"}
	return st
}

func apTask(code, title, status string, round int, last string) map[string]any {
	return map[string]any{"code": code, "title": title, "wave": 0, "status": status, "round": round, "max_rounds": 3,
		"last_failure": last, "change_set": "CHG-1", "park_reason": ""}
}

// statusSequence serves each status in turn, then the last one forever.
func (f *fakeDaemon) statusSequence(statuses ...map[string]any) *int {
	var mu sync.Mutex
	n := 0
	f.mux.HandleFunc("GET "+apStatusPath, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		i := n
		if n < len(statuses)-1 {
			n++
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(statuses[i])
	})
	return &n
}

func fastPolling(t *testing.T) {
	t.Helper()
	prev := autopilotPollInterval
	autopilotPollInterval = time.Millisecond
	t.Cleanup(func() { autopilotPollInterval = prev })
}

func TestReleaseShowPrintsTheRunReport(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.statusSequence(apTestStatus("complete", false, []map[string]any{apTask("TASK-1", "export endpoint", "applied", 2, "")}))
	out, _, err := run(t, "release", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Run report", "DEMO",
		"REQ-1", "◐ needs you", "✓ test -f hello.txt (exit 0)", "AC-2", "manual: looks right in Safari", "needs a browser",
		"abcdef01", "unsigned",
		"suppression", "adds //nolint", "test count", "not measured",
		"$1.25 measured", "4.0 agent minutes unmeasured", "3 of 12 rounds",
		"not merged", "release_gate", "2 item(s) need you", "idea release approve",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(out), "Run report") {
		t.Errorf("the report does not start with its heading:\n%s", out)
	}
	jsonOut, _, err := run(t, "release", "show", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if json.Unmarshal([]byte(jsonOut), &st) != nil || st["state"] != "complete" {
		t.Fatalf("--json = %s", jsonOut)
	}
}

func TestReleaseApproveDiscard(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	var bodies []string
	var mu sync.Mutex
	answer := map[string]any{"merged": true, "skipped_reason": "", "merge_sha": "0123456789abcdef", "pr_url": ""}
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/release/approve", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	})
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/release/discard", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	out, _, err := run(t, "release", "approve")
	if err != nil || !strings.Contains(out, "merged into your branch") || !strings.Contains(out, "01234567") {
		t.Fatalf("approve = %q, %v", out, err)
	}
	if bodies[0] != `{"pr":false}` {
		t.Fatalf("approve sent %s", bodies[0])
	}

	answer = map[string]any{"merged": false, "skipped_reason": "merging idea/csv into main would conflict", "merge_sha": "", "pr_url": ""}
	out, _, err = run(t, "release", "approve")
	if err == nil || !strings.Contains(out, "not merged") || !strings.Contains(err.Error(), "would conflict") {
		t.Fatalf("a skipped merge = %q, %v; want an error", out, err)
	}
	if got := classify(err).ExitCode; got != 4 {
		t.Fatalf("exit code = %d, want 4 (conflict)", got)
	}
	if !strings.Contains(classify(err).Hint, "--pr") {
		t.Fatalf("hint = %q, want the --pr way out", classify(err).Hint)
	}

	answer = map[string]any{"merged": false, "skipped_reason": "", "merge_sha": "", "pr_url": "https://example.test/pr/9"}
	out, _, err = run(t, "release", "approve", "--pr")
	if err != nil || !strings.Contains(out, "https://example.test/pr/9") || bodies[len(bodies)-1] != `{"pr":true}` {
		t.Fatalf("approve --pr = %q, %v, body %v", out, err, bodies)
	}

	out, _, err = run(t, "release", "discard")
	if err != nil || !strings.Contains(out, "discarded") {
		t.Fatalf("discard = %q, %v", out, err)
	}

	// --pr belongs to approve only.
	if _, _, err := run(t, "release", "discard", "--pr"); err == nil {
		t.Fatal("discard accepted --pr")
	}
	if _, _, err := run(t, "release"); err == nil {
		t.Fatal("release with no subcommand was accepted")
	}
}

func TestReleaseDiscardRefusalIsTheDaemons(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.fail("POST /api/v1/projects/{projectId}/initiatives/{id}/release/discard", http.StatusConflict,
		"git: the release branch is not merged: idea/csv has commits that are not in main")
	_, _, err := run(t, "release", "discard")
	if err == nil || !strings.Contains(err.Error(), "not merged") || classify(err).ExitCode != 4 {
		t.Fatalf("discard = %v", err)
	}
}

func TestRunUntilDoneFollowsTheDriver(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	first := apTestStatus("running", true, []map[string]any{apTask("TASK-1", "export endpoint", "running", 1, ""), apTask("TASK-2", "CSV writer", "waiting", 0, "")})
	f.statusSequence(
		first, // `run` reads the status once, then follows it
		first,
		apTestStatus("running", true, []map[string]any{apTask("TASK-1", "export endpoint", "applied", 2, ""), apTask("TASK-2", "CSV writer", "running", 1, "tests failed")}),
		apMerged(apTestStatus("complete", false, []map[string]any{apTask("TASK-1", "export endpoint", "applied", 2, ""), apTask("TASK-2", "CSV writer", "applied", 1, "")})),
	)
	out, _, err := run(t, "run", "--until-done")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"TASK-1", "● running", "✓ applied", "○ waiting", "(last: tests failed)", "Run report", "DEMO"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if f.asked("autopilot/resume") {
		t.Error("run started a second driver while one was running")
	}
}

func TestRunStartsADriverWhenNoneRuns(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	waiting := apTestStatus("waiting", false, nil)
	f.statusSequence(
		waiting, waiting, waiting, waiting,
		apMerged(apTestStatus("complete", false, []map[string]any{apTask("TASK-1", "a", "applied", 1, "")})),
	)
	posts := f.recordPosts("/api/v1/projects/p1/initiatives/ini-1/autopilot/resume")
	if _, _, err := run(t, "run"); err != nil {
		t.Fatal(err)
	}
	if len(*posts) == 0 {
		t.Fatalf("no driver was started: %v", f.requests)
	}
	// It only starts the driver: it never asks the daemon to unpark anything.
	for _, p := range *posts {
		if !strings.HasSuffix(p, `{"start_driver_only":true}`) {
			t.Fatalf("run sent %s to the resume route; it must send start_driver_only and nothing else", p)
		}
	}
}

func TestWatchNeverUnparks(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	waiting := apTestStatus("waiting", false, nil)
	f.statusSequence(waiting, waiting, waiting, waiting, waiting, waiting, waiting)
	posts := f.recordPosts("/api/v1/projects/p1/initiatives/ini-1/autopilot/resume")
	_, _, _ = run(t, "watch")
	for _, p := range *posts {
		if !strings.HasSuffix(p, `{"start_driver_only":true}`) {
			t.Fatalf("watch sent %s to the resume route", p)
		}
	}
}

// A run that completed but whose merge was skipped is not a clean exit.
func TestRunExitsGateUnmetWhenTheMergeWasSkipped(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.statusSequence(apTestStatus("complete", false, []map[string]any{apTask("TASK-1", "a", "applied", 1, "")}))
	out, _, err := run(t, "run")
	if err == nil {
		t.Fatalf("a completed run with a skipped merge exited 0:\n%s", out)
	}
	c := classify(err)
	if c.ExitCode != 5 || !strings.Contains(c.Hint, "idea release approve") || !strings.Contains(err.Error(), "merge was skipped") {
		t.Fatalf("exit %d, hint %q, err %v", c.ExitCode, c.Hint, err)
	}
	if !strings.Contains(out, "Run report") {
		t.Errorf("no report printed:\n%s", out)
	}
}

func TestRunEndsParkedWithTheGateExitCode(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.statusSequence(apTestStatus("parked", false, []map[string]any{apTask("TASK-1", "a", "parked", 3, "tests failed")}))
	out, _, err := run(t, "run", "--until-done")
	if err == nil {
		t.Fatal("a parked run exited 0")
	}
	if classify(err).ExitCode != 5 || !strings.Contains(classify(err).Hint, "idea inbox") {
		t.Fatalf("exit %d hint %q", classify(err).ExitCode, classify(err).Hint)
	}
	if !strings.Contains(out, "Run report") {
		t.Errorf("no report for a parked run:\n%s", out)
	}
}

func TestRunFailedExitsRunFailed(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.statusSequence(apTestStatus("failed", false, nil))
	_, _, err := run(t, "run")
	if err == nil || classify(err).ExitCode != 9 {
		t.Fatalf("a failed run = %v", err)
	}
}

func TestRunWithAutopilotOffUsesTheNextLoop(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	off := apTestStatus("off", false, nil)
	off["enabled"], off["driven"] = false, false
	f.statusSequence(off)
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/next", map[string]any{"action": "done"})
	out, _, err := run(t, "run", "--until-done")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Run report") {
		t.Errorf("no report after the next loop finished:\n%s", out)
	}
	if f.asked("autopilot/resume") {
		t.Error("an autopilot-off run tried to start a driver")
	}
}

func TestRunEventsStillWorks(t *testing.T) {
	// `run events` kept its meaning: a bare run no longer demands a subcommand,
	// but the old form still dispatches to the events printer.
	f := newFakeDaemon(t)
	f.seedInitiative()
	_, _, err := run(t, "run", "events")
	if err == nil || !strings.Contains(err.Error(), "usage: idea watch --events") {
		t.Fatalf("run events with no id = %v, want its usage", err)
	}
}

func TestWatchJSONStreamsEachChange(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.statusSequence(
		apTestStatus("running", true, []map[string]any{apTask("TASK-1", "a", "running", 1, "")}),
		apTestStatus("running", true, []map[string]any{apTask("TASK-1", "a", "running", 1, "")}),
		apTestStatus("merged", false, []map[string]any{apTask("TASK-1", "a", "applied", 1, "")}),
	)
	out, _, err := run(t, "watch", "--json")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d status objects, want 2 (an unchanged poll prints nothing):\n%s", len(lines), out)
	}
	for _, l := range lines {
		var st map[string]any
		if json.Unmarshal([]byte(l), &st) != nil || st["tasks"] == nil {
			t.Fatalf("not a status object: %s", l)
		}
	}
}

func TestWatchTable(t *testing.T) {
	fastPolling(t)
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.statusSequence(
		apTestStatus("running", true, []map[string]any{apTask("TASK-1", "export endpoint", "applied", 2, ""), apTask("TASK-2", "CSV writer", "running", 2, "tests failed")}),
		apTestStatus("complete", false, []map[string]any{apTask("TASK-1", "export endpoint", "applied", 2, ""), apTask("TASK-2", "CSV writer", "applied", 2, "")}),
	)
	out, _, err := run(t, "watch")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TASK-1  export endpoint", "✓ applied  CHG-1  1 fix round(s)", "● running  round 2/3  (last: tests failed)", "complete: why complete"} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	// A task is printed again only when its row changed.
	if strings.Count(out, "TASK-1  export endpoint") != 1 {
		t.Errorf("an unchanged row was printed twice:\n%s", out)
	}
}

func apInbox() map[string]any {
	return map[string]any{"items": []map[string]any{
		{"id": "ini-1:decision:DEC-1", "kind": "decision", "initiative_id": "ini-1", "title": "DEC-1: Which format?", "detail": "", "reason": "", "created_at": "2026-11-27T10:00:00Z",
			"actions": []map[string]any{
				{"label": "csv (recommended)", "method": "POST", "path": "/api/v1/projects/p1/decisions/d1/resolve", "body": map[string]any{"resolution": "csv"}},
				{"label": "tsv", "method": "POST", "path": "/api/v1/projects/p1/decisions/d1/resolve", "body": map[string]any{"resolution": "tsv"}},
			}},
		{"id": "ini-1:question:q1", "kind": "question", "initiative_id": "ini-1", "title": "Who reads it?", "detail": "", "reason": "", "created_at": "2026-11-27T10:01:00Z",
			"actions": []map[string]any{{"label": "Answer", "method": "POST", "path": "/api/v1/projects/p1/questions/q1/answer", "body": map[string]any{"answer": "<answer>"}}}},
		{"id": "ini-1:parked:TASK-2", "kind": "parked_task", "initiative_id": "ini-1", "title": "TASK-2 is parked: fix_rounds_exhausted", "detail": "no progress", "reason": "fix_rounds_exhausted", "created_at": "2026-11-27T10:02:00Z",
			"actions": []map[string]any{{"label": "Give it one more round", "method": "POST", "path": "/api/v1/projects/p1/initiatives/ini-1/autopilot/resume", "body": map[string]any{"task": "TASK-2"}}}},
		{"id": "ini-1:manual:REQ-1#1", "kind": "manual_criterion", "initiative_id": "ini-1", "title": "REQ-1 needs you", "detail": "", "reason": "", "created_at": "2026-11-27T10:03:00Z",
			"actions": []map[string]any{
				{"label": "Mark REQ-1 verified", "method": "POST", "path": "/api/v1/projects/p1/initiatives/ini-1/verify", "body": map[string]any{"requirement": "REQ-1", "pass": true}},
				{"label": "Mark REQ-1 failed", "method": "POST", "path": "/api/v1/projects/p1/initiatives/ini-1/verify", "body": map[string]any{"requirement": "REQ-1", "fail": true}},
			}},
		{"id": "ini-1:finding:f1", "kind": "finding", "initiative_id": "ini-1", "title": "x", "detail": "", "reason": "x", "created_at": "2026-11-27T10:04:00Z",
			"actions": []map[string]any{
				{"label": "Accept the risk", "method": "POST", "path": "/api/v1/projects/p1/findings/f1/disposition", "body": map[string]any{"disposition": "accepted_risk"}},
				{"label": "Reject the finding", "method": "POST", "path": "/api/v1/projects/p1/findings/f1/disposition", "body": map[string]any{"disposition": "rejected"}},
			}},
	}}
}

// recordPosts records the bodies POSTed to any path, answering {}.
func (f *fakeDaemon) recordPosts(pattern string) *[]string {
	var got []string
	var mu sync.Mutex
	f.mux.HandleFunc("POST "+pattern, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.URL.Path+" "+string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	return &got
}

func TestInboxListsEveryItemWithItsCommand(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/inbox", apInbox())
	out, _, err := run(t, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"5 item(s) need you", "decision:DEC-1", "idea resolve decision:DEC-1 <1 csv (recommended) | 2 tsv>",
		`idea resolve question:q1 "<answer>"`, "idea resolve parked:TASK-2", "manual:REQ-1#1"} {
		if !strings.Contains(out, want) {
			t.Errorf("inbox lacks %q:\n%s", want, out)
		}
	}
	js, _, err := run(t, "inbox", "--json")
	var parsed struct {
		Items []map[string]any `json:"items"`
	}
	if err != nil || json.Unmarshal([]byte(js), &parsed) != nil || len(parsed.Items) != 5 {
		t.Fatalf("--json = %s, %v", js, err)
	}
}

func TestInboxEmpty(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/inbox", map[string]any{"items": []any{}})
	out, _, err := run(t, "inbox")
	if err != nil || !strings.Contains(out, "inbox is empty") {
		t.Fatalf("empty inbox = %q, %v", out, err)
	}
	js, _, _ := run(t, "inbox", "--json")
	if !strings.Contains(js, `"items": []`) {
		t.Fatalf("--json = %s", js)
	}
}

func TestResolvePerformsTheItemsAction(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/inbox", apInbox())
	posts := f.recordPosts("/api/v1/projects/p1/decisions/d1/resolve")
	qposts := f.recordPosts("/api/v1/projects/p1/questions/q1/answer")
	pposts := f.recordPosts("/api/v1/projects/p1/initiatives/ini-1/autopilot/resume")
	vposts := f.recordPosts("/api/v1/projects/p1/initiatives/ini-1/verify")
	fposts := f.recordPosts("/api/v1/projects/p1/findings/f1/disposition")

	// A decision with no answer takes the recommended option; with a number, that one.
	if out, _, err := run(t, "resolve", "decision:DEC-1"); err != nil || !strings.Contains(out, "resolved") {
		t.Fatalf("resolve decision = %q, %v", out, err)
	}
	if _, _, err := run(t, "resolve", "decision:DEC-1", "2"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "resolve", "decision:DEC-1", "tsv"); err != nil {
		t.Fatal(err)
	}
	want := []string{`{"resolution":"csv"}`, `{"resolution":"tsv"}`, `{"resolution":"tsv"}`}
	for i, w := range want {
		if i >= len(*posts) || !strings.HasSuffix((*posts)[i], w) {
			t.Fatalf("decision posts = %v, want bodies %v", *posts, want)
		}
	}
	if _, _, err := run(t, "resolve", "decision:DEC-1", "9"); err == nil {
		t.Fatal("an answer that is not a choice was accepted")
	}

	// A question needs its answer and sends it.
	if _, _, err := run(t, "resolve", "question:q1"); err == nil || !strings.Contains(err.Error(), "needs an answer") {
		t.Fatalf("question with no answer = %v", err)
	}
	if _, _, err := run(t, "resolve", "question:q1", "the finance team"); err != nil || !strings.HasSuffix((*qposts)[0], `{"answer":"the finance team"}`) {
		t.Fatalf("question = %v, %v", err, *qposts)
	}

	// A parked task resumes, naming the task.
	out, _, err := run(t, "resolve", "parked:TASK-2")
	if err != nil || !strings.HasSuffix((*pposts)[0], `{"task":"TASK-2"}`) || !strings.Contains(out, "carries on by itself") {
		t.Fatalf("parked = %q, %v, %v", out, err, *pposts)
	}

	// A criterion that needs a person takes an explicit choice: a bare
	// resolve used to mark it verified (UX pass 2026-12). "1" verifies,
	// "failed" fails it, and a substring that fits both choices is refused.
	if _, _, err := run(t, "resolve", "manual:REQ-1#1"); err == nil || !strings.Contains(err.Error(), "several ways") || len(*vposts) != 0 {
		t.Fatalf("bare manual = %v, %v", err, *vposts)
	}
	for _, ans := range []string{"req", "REQ-1"} {
		if _, _, err := run(t, "resolve", "manual:REQ-1#1", ans); err == nil || len(*vposts) != 0 {
			t.Fatalf("ambiguous manual %q = %v, %v", ans, err, *vposts)
		}
	}
	if _, _, err := run(t, "resolve", "manual:REQ-1#1", "1"); err != nil || !strings.Contains((*vposts)[0], `"pass":true`) {
		t.Fatalf("manual = %v, %v", err, *vposts)
	}
	if _, _, err := run(t, "resolve", "manual:REQ-1#1", "failed"); err != nil || !strings.Contains((*vposts)[1], `"fail":true`) {
		t.Fatalf("manual fail = %v, %v", err, *vposts)
	}

	// A finding has two non-obvious ways out, so it asks which.
	if _, _, err := run(t, "resolve", "finding:f1"); err == nil || !strings.Contains(err.Error(), "several ways") {
		t.Fatalf("finding with no answer = %v", err)
	}
	if _, _, err := run(t, "resolve", "finding:f1", "accept"); err != nil || !strings.Contains((*fposts)[0], "accepted_risk") {
		t.Fatalf("finding = %v, %v", err, *fposts)
	}

	if _, _, err := run(t, "resolve", "decision:DEC-99"); err == nil || classify(err).ExitCode != 3 {
		t.Fatalf("an unknown inbox id = %v, want exit 3", err)
	}
}

// The original decision form is untouched.
func TestResolveDecisionFormStillWorks(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/decisions", []map[string]any{
		{"id": "d1", "code": "DEC-1", "question": "q", "options": []string{"a", "b"}, "status": "open"},
	})
	posts := f.recordPosts("/api/v1/projects/p1/decisions/d1/resolve")
	if out, _, err := run(t, "resolve", "DEC-1", "2"); err != nil || !strings.Contains(out, "→ b") || !strings.HasSuffix((*posts)[0], `{"resolution":"b"}`) {
		t.Fatalf("legacy resolve = %q, %v, %v", out, err, *posts)
	}
}

func gitRepoWithCommit(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "t"}, {"config", "user.email", "t@example.com"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "a.txt"}, {"commit", "-q", "-m", "seed"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// `idea new --autopilot` in a project with autopilot off turns it on, writes the
// default caps, says so in one line, and does not refuse.
func TestNewAutopilotTurnsItOnForTheProject(t *testing.T) {
	dir := gitRepoWithCommit(t)
	if err := os.MkdirAll(filepath.Join(dir, config.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, config.Dir, "harness.yaml"), []byte("network: disabled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	wrote, err := enableAutopilotForProject(dir, &out)
	if err != nil || !wrote {
		t.Fatalf("enable = %v, %v", wrote, err)
	}
	if n := strings.Count(strings.TrimSpace(out.String()), "\n"); n != 0 {
		t.Fatalf("%d lines printed, want one:\n%s", n+1, out.String())
	}
	cfg, err := config.Load(filepath.Join(dir, config.Dir))
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Harness.Autopilot
	if !a.Enabled || a.MaxRoundsPerTask != config.DefaultMaxRoundsPerTask || a.MaxReleaseMinutes != config.DefaultMaxReleaseMinutes || !a.AutoMergeEnabled() {
		t.Fatalf("autopilot = %+v, want enabled with the default caps", a)
	}
	// Already on: nothing is written, nothing is printed.
	out.Reset()
	if wrote, err := enableAutopilotForProject(dir, &out); err != nil || wrote || out.Len() != 0 {
		t.Fatalf("second enable = %v, %v, %q", wrote, err, out.String())
	}
}

// A folder that is not a git repository with a commit cannot run autopilot at
// all (it works in a worktree), so the flag says how to fix that.
func TestNewAutopilotNeedsAGitCommit(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, config.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, config.Dir, "harness.yaml"), []byte("network: disabled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if _, err := enableAutopilotForProject(dir, &out); err == nil || !strings.Contains(err.Error(), "git") {
		t.Fatalf("enable outside git = %v", err)
	}
	cfg, _ := config.Load(filepath.Join(dir, config.Dir))
	if cfg.Harness.Autopilot.Enabled {
		t.Fatal("autopilot was written outside a git repository")
	}
}

// The new commands are in the command table with help.
func TestAutopilotCommandsAreRegistered(t *testing.T) {
	for _, name := range []string{"run", "watch", "inbox", "release", "resolve"} {
		found := false
		for _, c := range commands() {
			for _, n := range c.names {
				if n == name {
					found = c.inHelp && c.summary != "" && c.usage != ""
				}
			}
		}
		if !found {
			t.Errorf("%s is not a documented command", name)
		}
	}
}

// Real run 12: a run parked on the verification gate has no inbox item, and
// the report ended "nothing needs you" under the park.
func TestRunReportParkedIsNotNothingNeedsYou(t *testing.T) {
	var b bytes.Buffer
	printRunReport(cliAPStatus{State: "parked", Why: "every task is done but the verification gate is not met (quality: docs_completeness fail)"}, &b)
	if strings.Contains(b.String(), "nothing needs you") || !strings.Contains(b.String(), "needs you: every task is done") {
		t.Fatalf("report:\n%s", b.String())
	}
	b.Reset()
	printRunReport(cliAPStatus{State: "merged", Why: "merged"}, &b)
	if !strings.Contains(b.String(), "nothing needs you") {
		t.Fatalf("a merged run with an empty inbox needs nobody:\n%s", b.String())
	}
}

// Real run 18: at prd_gate the approval item had no command while flagged
// questions were open, and `idea inbox` printed nothing under it; and after an
// answer the CLI said `idea run --until-done` though the next step was the
// approval.
func TestInboxAndAnswersAtAGate(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	inbox := apInbox()
	items := inbox["items"].([]map[string]any)
	inbox["items"] = append(items, map[string]any{"id": "ini-1:approval:PRD", "kind": "approval", "initiative_id": "ini-1",
		"title": "The PRD is ready for your approval", "detail": "first answer the 3 open question(s) flagged [NEEDS CLARIFICATION]",
		"reason": "prd_gate", "created_at": "2026-11-27T10:05:00Z", "actions": []any{}})
	f.json("GET /api/v1/projects/{projectId}/inbox", inbox)
	f.recordPosts("/api/v1/projects/p1/questions/q1/answer")
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/autopilot", map[string]any{"enabled": true, "state": "parked", "why": "gate"})

	out, _, err := run(t, "inbox")
	if err != nil || !strings.Contains(out, "first answer the 3 open question(s) flagged [NEEDS CLARIFICATION]") {
		t.Fatalf("inbox = %q, %v; want the approval item's detail when it has no command", out, err)
	}
	out, _, err = run(t, "resolve", "question:q1", "the finance team")
	if err != nil || !strings.Contains(out, "it waits on you") || strings.Contains(out, "--until-done") {
		t.Fatalf("resolve at a gate = %q, %v; want the inbox, not `idea run --until-done`", out, err)
	}
}

// `idea new --autopilot` exits 5 when the run stops on a person before the
// build, with the way on for that stop (real run 18 exited 0 at prd_gate).
func TestNewAutopilotStoppedNamesTheStop(t *testing.T) {
	for action, want := range map[string]string{
		"resolve prd-gate": "approve the PRD", "resolve prd": "approve the PRD",
		"resolve budget": "idea budget --set", "parked": "idea inbox",
	} {
		err := newAutopilotStopped(action)
		if classify(err).ExitCode != 5 {
			t.Errorf("%s: exit %d, want 5", action, classify(err).ExitCode)
		}
		var ce *cliError
		if !errors.As(err, &ce) || !strings.Contains(ce.hint, want) {
			t.Errorf("%s: %v; want a hint naming %q", action, err, want)
		}
	}
}
