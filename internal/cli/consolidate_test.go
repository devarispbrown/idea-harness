package cli

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// TestAliases is AC-12: every old command still dispatches to the handler it
// always had, prints exactly one deprecation line on stderr that names its
// replacement, and writes nothing else there or to stdout. The handlers are
// replaced by recorders, so the test needs no daemon and proves dispatch, not
// the handlers (their own tests keep running under the old names).
func TestAliases(t *testing.T) {
	cases := []struct {
		argv []string
		want string // "" = hidden but not deprecated
	}{
		{[]string{"next"}, "run"},
		{[]string{"next", "--until-human"}, "run --until-done"},
		{[]string{"advance"}, "run"},
		{[]string{"execute"}, "run"},
		{[]string{"retry"}, "run --retry"},
		{[]string{"verify"}, "run (runs every remaining step, not only the gate)"},
		{[]string{"verify", "--json"}, ""}, // --json: stderr is the JSON error object, so no note
		{[]string{"decisions", "--json"}, ""},
		{[]string{"changed"}, "status --changed"},
		{[]string{"decisions"}, "inbox --kind decisions"},
		{[]string{"questions"}, "inbox --kind questions"},
		{[]string{"triage"}, "inbox --kind triage"},
		{[]string{"reviews"}, "inbox --kind reviews"},
		{[]string{"answer", "q1", "text"}, "resolve"},
		{[]string{"reopen-decision", "DEC-1"}, "resolve --reopen"},
		{[]string{"accept-recommendations"}, "resolve --accept-all"},
		{[]string{"disposition", "f1", "fixed"}, "resolve"},
		{[]string{"assumption", "ASM-1", "accept"}, "resolve"},
		{[]string{"approve-plan"}, "approve PLAN"},
		{[]string{"apply", "CHG-1"}, "approve CHG-n --apply"},
		{[]string{"review", "CHG-1", "approve"}, "approve CHG-n (under autopilot the driver applies it; otherwise add --apply)"},
		{[]string{"review", "CHG-1", "reject"}, "reject CHG-n"},
		{[]string{"review", "CHG-1", "changes_requested"}, "reject CHG-n"},
		{[]string{"review", "CHG-1", "rerun"}, ""},
		{[]string{"revise"}, "reject PRD"},
		{[]string{"revise-plan"}, "reject PLAN"},
		{[]string{"prd"}, "show prd"},
		{[]string{"plan"}, "show plan"},
		{[]string{"tasks"}, "show tasks"},
		{[]string{"explain"}, "show explain"},
		{[]string{"export"}, "show --export"},
		{[]string{"diff"}, "show diff"},
		{[]string{"change", "CHG-1"}, "show change"},
		{[]string{"changes"}, "show change"},
		{[]string{"why", "requirement", "REQ-1"}, "trace"},
		{[]string{"impact", "requirement", "REQ-1"}, "trace"},
		{[]string{"risk"}, "gaps --risk"},
		{[]string{"logs"}, "watch --log"},
		{[]string{"run", "events", "current"}, "watch --events"},
		{[]string{"model"}, "setup model"},
		{[]string{"key", "list"}, "setup key"},
		{[]string{"env"}, "setup env"},
		{[]string{"executors", "setup"}, "setup executor"},
		// Hidden and not replaced: no note.
		{[]string{"executors"}, ""},
		{[]string{"add-task", "t", "--requirement", "REQ-1"}, ""},
		{[]string{"merge-tasks", "TASK-1", "TASK-2"}, ""},
		{[]string{"split-task", "TASK-1", "--title", "x", "--requirements", "REQ-1"}, ""},
		{[]string{"depends-on", "TASK-1", "--on", "TASK-2"}, ""},
		{[]string{"reorder", "TASK-1", "TASK-2"}, ""},
		{[]string{"docs"}, ""},
		{[]string{"budget"}, ""},
		{[]string{"reopen-phase", "architecture"}, ""},
		{[]string{"eval"}, ""},
		{[]string{"dev"}, ""},
		{[]string{"daemon", "status"}, ""},
		{[]string{"integrations"}, ""},
		// The current spellings never print a note.
		{[]string{"verify", "REQ-1", "--pass"}, ""},
		{[]string{"approve", "PRD"}, ""},
		{[]string{"approve"}, ""},
		{[]string{"resolve", "DEC-1", "1"}, ""},
		{[]string{"status"}, ""},
		{[]string{"run"}, ""},
		{[]string{"watch"}, ""},
	}

	// Every deprecated command in the table is covered by a case.
	covered := map[string]bool{}
	for _, tc := range cases {
		covered[tc.argv[0]] = true
	}
	for old := range deprecations {
		if !covered[old] {
			t.Errorf("deprecations lists %q but TestAliases has no case for it", old)
		}
	}

	// A table whose handlers only record that they ran.
	var ran string
	table := commands()
	for i := range table {
		c := table[i]
		if c.run == nil {
			continue
		}
		name := c.names[0]
		table[i].run = func(cmdArgs, io.Writer, io.Writer) error { ran = name; return nil }
	}

	for _, tc := range cases {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			ran = ""
			var out, errBuf bytes.Buffer
			if err := dispatch(table, tc.argv, &out, &errBuf, true); err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			if ran != tc.argv[0] {
				t.Errorf("ran handler %q, want %q: an alias must behave as it did", ran, tc.argv[0])
			}
			if out.Len() != 0 {
				t.Errorf("stdout must stay clean for --json: %q", out.String())
			}
			want := ""
			if tc.want != "" {
				repl, extra, _ := strings.Cut(tc.want, " (")
				if extra != "" {
					extra = " (" + extra
				}
				want = "note: 'idea " + strings.Join(noteName(tc.argv), " ") + "' is now 'idea " + repl + "'" + extra + "\n"
			}
			if errBuf.String() != want {
				t.Errorf("stderr = %q, want %q", errBuf.String(), want)
			}
		})
	}
}

// noteName is the old spelling a note quotes: the command, plus the
// sub-command for the two that are deprecated only with one.
func noteName(argv []string) []string {
	switch {
	case argv[0] == "next" && len(argv) > 1 && argv[1] == "--until-human":
		return []string{"next", "--until-human"}
	case argv[0] == "run" && len(argv) > 1 && argv[1] == "events":
		return []string{"run", "events"}
	case argv[0] == "executors" && len(argv) > 1 && argv[1] == "setup":
		return []string{"executors", "setup"}
	}
	return argv[:1]
}

// TestAliasesAreHidden is the other half of AC-12: none of the old names is in
// default help, and each is still in the table, so it dispatches.
func TestAliasesAreHidden(t *testing.T) {
	st := config.NewExperimentalState(config.ExperimentalConfig{}, nil)
	var out bytes.Buffer
	usageFor(&out, st)
	listed := map[string]bool{}
	for _, c := range commands() {
		if c.shownIn(st) {
			listed[primaryToken(c)] = true
		}
	}
	for old := range deprecations {
		if helpTokens[old] {
			continue // approve, resolve… reuse a name the new surface keeps
		}
		if listed[old] {
			t.Errorf("%q is a deprecated alias and must not be in default `idea help`", old)
		}
		found := false
		for _, c := range commands() {
			for _, n := range c.names {
				if n == old && c.run != nil {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("%q no longer dispatches: an old command must keep working", old)
		}
	}
}

// TestExperimentalHelp is AC-16 on the CLI side: the deferred features are
// absent from default help and listed again by their flag or by being in use,
// and the commands work either way.
func TestExperimentalHelp(t *testing.T) {
	hidden := map[string]string{
		"objectives": config.ExpOutcomes, "metrics": config.ExpOutcomes,
		"capture": config.ExpCapture, "remote": config.ExpRemote, "runs": config.ExpOpenHands,
	}
	rowsOf := func(st config.ExperimentalState) map[string]bool {
		m := map[string]bool{}
		for _, c := range commands() {
			if c.shownIn(st) {
				m[strings.Join(strings.Fields(c.usage)[:min(2, len(strings.Fields(c.usage)))], " ")] = true
				m[primaryToken(c)] = true
			}
		}
		return m
	}
	off := rowsOf(config.NewExperimentalState(config.ExperimentalConfig{}, nil))
	for tok := range hidden {
		if off[tok] {
			t.Errorf("%s is experimental and must not be in default help", tok)
		}
	}
	for _, sub := range []string{"ui pair", "ui sessions", "channel telegram", "channel email"} {
		if off[sub] {
			t.Errorf("%q is experimental and must not be in default help", sub)
		}
	}
	// Slack and the web UI address are not experimental (H1).
	for _, keep := range []string{"channel slack", "ui", "channel"} {
		if !off[keep] {
			t.Errorf("%q must stay in default help", keep)
		}
	}

	for tok, flag := range hidden {
		st := config.NewExperimentalState(config.ExperimentalConfig{
			Outcomes: flag == config.ExpOutcomes, Capture: flag == config.ExpCapture,
			Remote: flag == config.ExpRemote, OpenHands: flag == config.ExpOpenHands,
		}, nil)
		if !rowsOf(st)[tok] {
			t.Errorf("experimental.%s: true must list %q", flag, tok)
		}
	}
	on := rowsOf(config.NewExperimentalState(config.ExperimentalConfig{Pairing: true, Channels: true}, nil))
	for _, sub := range []string{"ui pair", "ui sessions", "channel telegram", "channel email"} {
		if !on[sub] {
			t.Errorf("%q should return with its flag", sub)
		}
	}

	// A hidden command still dispatches.
	for tok := range hidden {
		found := false
		for _, c := range commands() {
			for _, n := range c.names {
				if n == tok && c.run != nil {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("%s must keep working while it is not listed", tok)
		}
	}
}

// TestExperimentalHelpFromProject reads the project's own config, as `idea
// help` does: a flag lists the feature, and use alone lists it and says so.
func TestExperimentalHelpFromProject(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	help := func(harness string) string {
		dir := t.TempDir()
		cfgDir := filepath.Join(dir, config.Dir)
		if err := os.MkdirAll(cfgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "harness.yaml"), []byte(harness), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		var out bytes.Buffer
		usage(&out)
		return out.String()
	}

	if h := help("network: disabled\n"); strings.Contains(h, "objectives") || strings.Contains(h, "capture token") {
		t.Errorf("a project that uses none of it must not list it:\n%s", h)
	}

	h := help("experimental:\n  outcomes: true\n  capture: true\n")
	for _, want := range []string{"objectives", "metric add", "capture token"} {
		if !strings.Contains(h, want) {
			t.Errorf("experimental flags on, but help lacks %q", want)
		}
	}
	if strings.Contains(h, "in use here") {
		t.Errorf("a flagged feature needs no suggestion:\n%s", h)
	}

	// Already in use, flag absent: shown, with one line suggesting the flag.
	h = help("integrations:\n  telegram: {}\n")
	if !strings.Contains(h, "channel telegram") {
		t.Errorf("a configured Telegram channel must stay visible:\n%s", h)
	}
	if n := strings.Count(h, "in use here"); n != 1 || !strings.Contains(h, "experimental.channels: true") {
		t.Errorf("want exactly one line suggesting experimental.channels, got %d:\n%s", n, h)
	}
}

// approveHarness registers the endpoints `approve CHG-1` touches.
func approveHarness(t *testing.T, status, apState string) *fakeDaemon {
	t.Helper()
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/change-sets/{id}", map[string]any{
		"id": "cs-1", "human_id": "CHG-1", "initiative_id": "ini-1", "status": status,
	})
	f.json("POST /api/v1/projects/{projectId}/change-sets/{id}/review", map[string]any{})
	f.json("POST /api/v1/projects/{projectId}/change-sets/{id}/apply", map[string]any{"operation_id": "op-1"})
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/autopilot", map[string]any{"state": apState})
	return f
}

// TestApproveChangeApplyRule is H5: `approve CHG-n` applies only when
// autopilot drives the initiative, and says how to apply otherwise.
func TestApproveChangeApplyRule(t *testing.T) {
	t.Run("autopilot off approves and prints the hint", func(t *testing.T) {
		f := approveHarness(t, "review_required", "off")
		stdout, _, err := run(t, "approve", "CHG-1")
		if err != nil {
			t.Fatal(err)
		}
		if !f.asked("/review") || f.asked("/apply") {
			t.Errorf("must approve without applying: %v", f.requests)
		}
		if !strings.Contains(stdout, "idea approve CHG-1 --apply") {
			t.Errorf("missing the apply hint:\n%s", stdout)
		}
	})
	t.Run("autopilot on approves only and leaves the apply to the driver", func(t *testing.T) {
		f := approveHarness(t, "review_required", "running")
		stdout, _, err := run(t, "approve", "CHG-1")
		if err != nil {
			t.Fatal(err)
		}
		if !f.asked("/review") || f.asked("/apply") {
			t.Errorf("must approve and not apply: %v", f.requests)
		}
		if !strings.Contains(stdout, "autopilot applies it") {
			t.Errorf("should say the driver applies it:\n%s", stdout)
		}
	})
	for status, phrase := range map[string]string{"applying": "being applied", "applied": "already applied"} {
		t.Run("already "+status+" is success", func(t *testing.T) {
			f := approveHarness(t, status, "running")
			stdout, _, err := run(t, "approve", "CHG-1")
			if err != nil {
				t.Fatalf("exit must be 0: %v", err)
			}
			if f.asked("/review") || f.asked("/apply") {
				t.Errorf("nothing left to send: %v", f.requests)
			}
			if !strings.Contains(stdout, phrase) {
				t.Errorf("should say so: %q", stdout)
			}
		})
	}
	t.Run("--apply overrides autopilot off", func(t *testing.T) {
		f := approveHarness(t, "review_required", "off")
		if _, _, err := run(t, "approve", "CHG-1", "--apply"); err != nil {
			t.Fatal(err)
		}
		if !f.asked("/review") || !f.asked("/apply") {
			t.Errorf("--apply must apply: %v", f.requests)
		}
	})
	t.Run("--no-apply overrides autopilot on", func(t *testing.T) {
		f := approveHarness(t, "review_required", "running")
		if _, _, err := run(t, "approve", "CHG-1", "--no-apply"); err != nil {
			t.Fatal(err)
		}
		if !f.asked("/review") || f.asked("/apply") {
			t.Errorf("--no-apply must not apply: %v", f.requests)
		}
	})
	t.Run("--apply on an already approved change set only applies", func(t *testing.T) {
		f := approveHarness(t, "approved", "off")
		if _, _, err := run(t, "approve", "CHG-1", "--apply"); err != nil {
			t.Fatal(err)
		}
		if f.asked("/review") || !f.asked("/apply") {
			t.Errorf("the hint's own command must work: %v", f.requests)
		}
	})
	t.Run("--apply with --no-apply is a usage error", func(t *testing.T) {
		approveHarness(t, "review_required", "off")
		if _, _, err := run(t, "approve", "CHG-1", "--apply", "--no-apply"); err == nil {
			t.Fatal("contradictory flags must fail")
		}
	})
}

// TestConsolidatedRouting checks the new verbs reach the handler they absorbed.
func TestConsolidatedRouting(t *testing.T) {
	t.Run("reject CHG-n sends the review verdict", func(t *testing.T) {
		f := approveHarness(t, "review_required", "off")
		if _, _, err := run(t, "reject", "CHG-1"); err != nil {
			t.Fatal(err)
		}
		if !f.asked("/change-sets/CHG-1/review") {
			t.Errorf("reject must post a review: %v", f.requests)
		}
	})
	t.Run("resolve falls back from a decision to a question", func(t *testing.T) {
		f := newFakeDaemon(t)
		f.seedInitiative()
		f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/decisions", []map[string]any{})
		f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/questions", []map[string]any{
			{"id": "41d2b350b21baa8b875585217bf0bf94", "question": "Where do API keys live?", "status": "open"},
		})
		f.json("POST /api/v1/projects/{projectId}/questions/{id}/answer", map[string]any{})
		if _, _, err := run(t, "resolve", "41d2b3", "in .env"); err != nil {
			t.Fatal(err)
		}
		if !f.asked("/questions/41d2b350b21baa8b875585217bf0bf94/answer") {
			t.Errorf("resolve must answer the question: %v", f.requests)
		}
	})
	t.Run("resolve --accept-all takes every recommendation", func(t *testing.T) {
		f := newFakeDaemon(t)
		f.seedInitiative()
		f.json("POST /api/v1/projects/{projectId}/initiatives/{id}/decisions/accept-recommendations",
			map[string]any{"resolved": []string{"DEC-1"}, "skipped": []any{}})
		stdout, _, err := run(t, "resolve", "--accept-all")
		if err != nil || !strings.Contains(stdout, "DEC-1") {
			t.Fatalf("%v\n%s", err, stdout)
		}
		if !f.asked("/decisions/accept-recommendations") {
			t.Errorf("--accept-all never looked at the decisions: %v", f.requests)
		}
	})
	t.Run("show prd refuses --json", func(t *testing.T) {
		f := newFakeDaemon(t)
		f.seedInitiative()
		if _, _, err := run(t, "show", "prd", "--json"); err == nil {
			t.Fatal("a markdown artifact has no --json; the old `plan` refused it too")
		}
	})
	t.Run("show tasks lists the plan's tasks", func(t *testing.T) {
		f := newFakeDaemon(t)
		f.seedInitiative()
		stdout, _, err := run(t, "show", "tasks")
		if err != nil || !strings.Contains(stdout, "TASK-1") {
			t.Fatalf("err %v, stdout:\n%s", err, stdout)
		}
	})
	t.Run("inbox --kind rejects an unknown kind", func(t *testing.T) {
		f := newFakeDaemon(t)
		f.seedInitiative()
		if _, _, err := run(t, "inbox", "--kind", "vibes"); err == nil {
			t.Fatal("an unknown --kind must fail")
		}
	})
	t.Run("setup forwards to the command it groups", func(t *testing.T) {
		f := newFakeDaemon(t)
		f.seedInitiative()
		stdout, stderr, err := run(t, "setup", "key", "list")
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if strings.Contains(stderr, "note:") {
			t.Errorf("the new spelling must not scold: %q", stderr)
		}
		_ = stdout
	})
	t.Run("setup with no kind is a usage error", func(t *testing.T) {
		if _, _, err := run(t, "setup"); err == nil {
			t.Fatal("setup needs a kind")
		}
	})
}

// failedHarness is a failed initiative with autopilot off, and a recorder for
// the retry endpoint.
func failedHarness(t *testing.T, apState string) (*fakeDaemon, *[]string) {
	t.Helper()
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/autopilot", map[string]any{"state": apState})
	f.seedNextSequence(&scriptedNext{actions: []string{"failed", "failed"}, reason: "framing: status 401"}, "succeeded")
	f.providers.DefaultModel = "demo/demo"
	var bodies []string
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"operation_id":""}`))
	})
	return f, &bodies
}

// TestRunStopsOnAFailedInitiative: a plain `idea run` does not retry for you.
// It stops with exit 9 and names `idea run --retry`.
func TestRunStopsOnAFailedInitiative(t *testing.T) {
	f, bodies := failedHarness(t, "off")
	_, _, err := run(t, "run")
	if err == nil {
		t.Fatal("run on a failed initiative must fail")
	}
	rep := classify(err)
	if rep.ExitCode != 9 || rep.Kind != kindRunFailed {
		t.Errorf("exit %d kind %s, want 9 run_failed", rep.ExitCode, rep.Kind)
	}
	if !strings.Contains(err.Error(), "idea run --retry") {
		t.Errorf("the failure must name `idea run --retry`: %v", err)
	}
	if len(*bodies) != 0 || f.asked("/retry") {
		t.Errorf("plain run must not retry: %v", f.requests)
	}
}

// TestRunRetriesAFailedInitiative: `--retry` retries once, passes --model and
// --note to the retry endpoint, and never loops.
func TestRunRetriesAFailedInitiative(t *testing.T) {
	_, bodies := failedHarness(t, "off")
	if _, _, err := run(t, "run", "--retry", "--model", "openai/gpt-5", "--note", "smaller diff"); err != nil {
		t.Fatalf("run --retry: %v", err)
	}
	if len(*bodies) != 1 {
		t.Fatalf("retried %d times, want exactly once: %v", len(*bodies), *bodies)
	}
	if !strings.Contains((*bodies)[0], `"model":"openai/gpt-5"`) || !strings.Contains((*bodies)[0], `"note":"smaller diff"`) {
		t.Errorf("flags not passed through: %s", (*bodies)[0])
	}
}

func TestRunRetryDefaultsToTheConfiguredModel(t *testing.T) {
	_, bodies := failedHarness(t, "off")
	if _, _, err := run(t, "run", "--retry"); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], `"model":"demo/demo"`) {
		t.Errorf("want one retry on the default model, got %v", *bodies)
	}
}

// With no model configured (the no-key try-out), --retry runs on the demo
// provider instead of refusing with "no model configured" (UX pass 2026-12).
func TestRunRetryInDemoModeUsesTheDemoProvider(t *testing.T) {
	f, bodies := failedHarness(t, "off")
	f.providers.DefaultModel, f.providers.Demo = "", true
	if _, _, err := run(t, "run", "--retry"); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], `"model":"idea-harness-default"`) {
		t.Errorf("want one retry on the demo provider, got %v", *bodies)
	}
}

func TestRunModelAndNoteNeedRetry(t *testing.T) {
	failedHarness(t, "off")
	if _, _, err := run(t, "run", "--model", "x"); err == nil {
		t.Fatal("--model without --retry must be a usage error")
	}
}

// The retry alias keeps its flags and names `run --retry`.
func TestRetryAliasStillWorks(t *testing.T) {
	_, bodies := failedHarness(t, "off")
	_, stderr, err := run(t, "retry", "--model", "x/y")
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "note: 'idea retry' is now 'idea run --retry'\n" {
		t.Errorf("stderr = %q", stderr)
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], `"model":"x/y"`) {
		t.Errorf("bodies = %v", *bodies)
	}
}

// Under autopilot, --retry restarts the driver after the retry.
func TestRunRetryRestartsTheAutopilotDriver(t *testing.T) {
	f, bodies := failedHarness(t, "failed")
	f.json("POST /api/v1/projects/{projectId}/initiatives/{id}/autopilot/resume", map[string]any{"state": "running"})
	_, _, _ = run(t, "run", "--retry")
	if len(*bodies) != 1 {
		t.Fatalf("retried %d times, want once", len(*bodies))
	}
	if !f.asked("/autopilot") {
		t.Errorf("the driver was not asked for after the retry: %v", f.requests)
	}
	last := f.requests[len(f.requests)-1]
	if strings.Contains(last, "/retry") {
		t.Errorf("nothing followed the retry: %v", f.requests)
	}
}
