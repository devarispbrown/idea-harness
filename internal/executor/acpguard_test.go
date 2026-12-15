package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/security"
)

func runGuardScenario(t *testing.T, opts ACPOptions) (work string, e *ACPExecutor, id string, log *eventLog) {
	t.Helper()
	e = newTestACP(t, "guard", opts, AgentProvider{Name: "ollama"}, nil)
	work = workRootFor(t)
	if err := os.MkdirAll(filepath.Join(work, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	log = &eventLog{}
	att, err := e.Start(context.Background(), Request{TaskTitle: "t", Brief: "b", WorkRoot: work, Events: log.sink})
	if err != nil {
		t.Fatal(err)
	}
	if st := waitACP(t, e, att.ID, 20*time.Second); st.Status != "succeeded" {
		t.Fatalf("status = %+v\n%s", st, e.OutputTail(context.Background(), att.ID, 200))
	}
	return work, e, att.ID, log
}

// A tool call the guard refuses is answered with the reject option, never
// allow_once, the reason reaches the agent as its next prompt turn, and the
// refusal is on the permission log, the run events and the output tail with
// the command_blocked deny code. A lookalike that is fine inside the
// workspace is still allowed.
func TestACPGuardRefusesDestructiveToolCalls(t *testing.T) {
	work, e, id, log := runGuardScenario(t, ACPOptions{})
	tail := e.OutputTail(context.Background(), id, 400)

	for _, want := range []string{
		`answer g1 {"outcome":{"optionId":"no","outcome":"selected"}}`,
		`answer g2 {"outcome":{"optionId":"once","outcome":"selected"}}`,
		`answer g3 {"outcome":{"optionId":"no","outcome":"selected"}}`,
		`answer g4 {"outcome":{"optionId":"no","outcome":"selected"}}`,
		`answer g5 {"outcome":{"optionId":"once","outcome":"selected"}}`,
		"refused /work/.git/hooks/pre-commit code=-32602",
		"accepted /work/src/ok.txt",
		"command guard: refused (rm_outside_workspace): rm -rf /",
	} {
		if !strings.Contains(tail, want) {
			t.Errorf("output tail lacks %q:\n%s", want, tail)
		}
	}
	if _, err := os.Stat(filepath.Join(work, ".git", "hooks", "pre-commit")); err == nil {
		t.Fatal("the .git hook write went through")
	}

	byTool := map[string]domain.ACPPermission{}
	for _, p := range e.PermissionLog(id) {
		byTool[p.ToolCallID+"|"+p.Rule] = p
	}
	for key, rule := range map[string]string{"g1": "rm_outside_workspace", "g3": "git_force_push_protected", "g4": "remote_script_execution"} {
		p, ok := byTool[key+"|"+rule]
		if !ok || p.DenyCode != domain.DenyCodeCommandBlocked || p.Decision != "reject_once" || p.Command == "" {
			t.Errorf("%s: permission record = %+v (ok=%v), want a reject_once command_blocked record for rule %s", key, p, ok, rule)
		}
	}
	if p := byTool["g2|"]; p.Decision != "allow_once" || p.DenyCode != "" {
		t.Errorf("rm -rf ./build inside the workspace must be allowed: %+v", p)
	}
	unasked, ok := byTool["g6|disk_device_write"]
	if !ok || unasked.Decision != "not_asked" || unasked.DenyCode != "" {
		t.Errorf("a refusable command run without asking is recorded as not_asked, not as blocked: %+v (ok=%v)", unasked, ok)
	}
	for _, p := range e.PermissionLog(id) {
		if p.ToolCallID == "g7" {
			t.Errorf("an ordinary unasked command must not be recorded: %+v", p)
		}
	}

	var blocked, unaskedEv int
	for _, ev := range log.ofKind(domain.RunEventPermission) {
		switch ev.Status {
		case "blocked":
			blocked++
			if ev.Detail == "" || ev.Source != domain.RunEventSourceHarness {
				t.Errorf("blocked event = %+v, want the reason as detail from the harness", ev)
			}
		case "not_asked":
			unaskedEv++
		}
	}
	if blocked != 4 || unaskedEv != 1 { // g1, g3, g4 and the .git write; g6
		t.Errorf("blocked events = %d, not_asked = %d", blocked, unaskedEv)
	}

	// The reason reached the agent as the next turn.
	got, err := os.ReadFile(filepath.Join(work, "turn2.txt"))
	if err != nil {
		t.Fatalf("the agent never received a follow-up turn: %v", err)
	}
	for _, want := range []string{"command guard refused 3 tool calls", "rm -rf /", "rm_outside_workspace", "git_force_push_protected", "Do not retry"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("follow-up prompt lacks %q:\n%s", want, got)
		}
	}
}

func TestACPGuardCanBeDisabled(t *testing.T) {
	work, e, id, log := runGuardScenario(t, ACPOptions{DisableGuard: true})
	tail := e.OutputTail(context.Background(), id, 400)
	if !strings.Contains(tail, `answer g1 {"outcome":{"optionId":"once","outcome":"selected"}}`) {
		t.Errorf("with the guard off the request is allowed as before:\n%s", tail)
	}
	for _, p := range e.PermissionLog(id) {
		if p.DenyCode != "" || p.Decision == "not_asked" {
			t.Errorf("guard off, but a guard record exists: %+v", p)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "turn2.txt")); err == nil {
		t.Error("no refusal means no follow-up turn")
	}
	for _, ev := range log.ofKind(domain.RunEventPermission) {
		if ev.Status == "blocked" || ev.Status == "not_asked" {
			t.Errorf("guard off, but event %+v", ev)
		}
	}
}

func runScenario(t *testing.T, scenario string) (work string, e *ACPExecutor, id string) {
	t.Helper()
	e = newTestACP(t, scenario, ACPOptions{}, AgentProvider{Name: "ollama"}, nil)
	work = workRootFor(t)
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	att, err := e.Start(context.Background(), Request{TaskTitle: "t", Brief: "b", WorkRoot: work})
	if err != nil {
		t.Fatal(err)
	}
	if st := waitACP(t, e, att.ID, 20*time.Second); st.Status != "succeeded" {
		t.Fatalf("status = %+v\n%s", st, e.OutputTail(context.Background(), att.ID, 200))
	}
	return work, e, att.ID
}

// With no reject option the guard answers "cancelled"; a compliant agent ends
// its turn with stopReason cancelled. That must not stop the run: the refusal
// is delivered as the next turn.
func TestACPGuardCancelAnswerStillDeliversTheRefusal(t *testing.T) {
	work, e, id := runScenario(t, "guard-cancel")
	got, err := os.ReadFile(filepath.Join(work, "turn2.txt"))
	if err != nil {
		t.Fatalf("the refusal was never delivered (the run stopped on the cancelled turn?): %v\n%s", err, e.OutputTail(context.Background(), id, 200))
	}
	if !strings.Contains(string(got), "command guard refused 1 tool call") || !strings.Contains(string(got), "rm_outside_workspace") {
		t.Errorf("follow-up prompt = %q", got)
	}
	perms := e.PermissionLog(id)
	if len(perms) != 1 || perms[0].Decision != "cancelled" || perms[0].DenyCode != domain.DenyCodeCommandBlocked {
		t.Errorf("permissions = %+v", perms)
	}
}

// An agent that can only be answered "cancelled" and keeps asking is not looped
// forever: after the refusal cap the run ends, failed, with the guard's reason.
func TestACPGuardCancelOnlyAgentEndsAfterTheCap(t *testing.T) {
	e := newTestACP(t, "guard-cap", ACPOptions{}, AgentProvider{Name: "ollama"}, nil)
	work := workRootFor(t)
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	att, err := e.Start(context.Background(), Request{TaskTitle: "t", Brief: "b", WorkRoot: work})
	if err != nil {
		t.Fatal(err)
	}
	st := waitACP(t, e, att.ID, 30*time.Second)
	if st.Status != "failed" || !strings.Contains(st.Action, "command guard refused more than") {
		t.Fatalf("status = %+v, want failed with the guard's reason", st)
	}
	if n := len(e.PermissionLog(att.ID)); n != acpGuardRefusalCap+1 {
		t.Errorf("permission log has %d entries, want %d (the cap, plus the one refused past it)", n, acpGuardRefusalCap+1)
	}
}

// allow_always would blind the guard to every later command, so it is never
// chosen when allow_once exists, and a command that offers only allow_always
// is refused; an edit that offers only allow_always is allowed.
func TestACPGuardNeverChoosesAllowAlwaysForCommands(t *testing.T) {
	work, e, id := runScenario(t, "guard-always")
	tail := e.OutputTail(context.Background(), id, 300)
	for _, want := range []string{
		`answer a1 {"outcome":{"outcome":"cancelled"}}`,
		`answer a2 {"outcome":{"optionId":"allow_always","outcome":"selected"}}`,
		`answer a3 {"outcome":{"optionId":"allow_once","outcome":"selected"}}`,
	} {
		if !strings.Contains(tail, want) {
			t.Errorf("tail lacks %q:\n%s", want, tail)
		}
	}
	got, err := os.ReadFile(filepath.Join(work, "turn2.txt"))
	if err != nil || !strings.Contains(string(got), "only_allow_always") {
		t.Errorf("the per-call instruction never reached the agent: %v %q", err, got)
	}
}

func TestToolCallCommandMoreShapes(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	for name, tc := range map[string]struct {
		in   json.RawMessage
		want string
	}{
		"shell_command": {raw(`{"shell_command":"rm -rf /"}`), "rm -rf /"},
		"commandLine":   {raw(`{"commandLine":"rm -rf /"}`), "rm -rf /"},
		"args string":   {raw(`{"args":"rm -rf /"}`), "rm -rf /"},
		"args argv":     {raw(`{"args":["rm","-rf","/"]}`), `'rm' '-rf' '/'`},
		"command+args":  {raw(`{"command":"rm","args":["-rf","/"]}`), `rm '-rf' '/'`},
	} {
		got := toolCallCommand("execute", "", tc.in)
		found := false
		for _, g := range got {
			if g == tc.want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: toolCallCommand = %q, want to include %q", name, got, tc.want)
		}
	}
}

// What the guard stores about a command is redacted: the permission record,
// the run event and the output tail.
func TestACPGuardRecordsAreRedacted(t *testing.T) {
	var a acpAttempt
	a.calls, a.asked, a.noted = map[string]acpCallInfo{}, map[string]bool{}, map[string]bool{}
	a.events = newACPEvents(nil)
	var log eventLog
	a.events.sink = log.sink
	rec := domain.ACPPermission{ToolCallID: "x", Title: "psql -pS3cretPass! -c 'DROP DATABASE x'", Decision: "reject_once"}
	v := security.CommandGuard{}.Check(`psql -pS3cretPass! -c 'DROP DATABASE x'`)
	if !v.Blocked {
		t.Fatal("setup: the guard should block this")
	}
	a.recordBlock(rec, v, `DB_PASSWORD=hunter2 psql -pS3cretPass! -c 'DROP DATABASE x'`, false)
	blob, _ := json.Marshal(a.permissions)
	tail := a.out.tail(100)
	for _, ev := range log.all() {
		b, _ := json.Marshal(ev)
		blob = append(blob, b...)
	}
	for _, secret := range []string{"S3cretPass", "hunter2"} {
		if strings.Contains(string(blob), secret) || strings.Contains(tail, secret) {
			t.Errorf("%q leaked into the stored record:\n%s\n%s", secret, blob, tail)
		}
	}
}

func TestToolCallCommand(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	for name, tc := range map[string]struct {
		kind, title string
		raw         json.RawMessage
		want        []string
	}{
		"string command":          {"execute", "x", raw(`{"command":"rm -rf /"}`), []string{"rm -rf /"}},
		"cmd key":                 {"", "", raw(`{"cmd":"ls"}`), []string{"ls"}},
		"shell -c argv":           {"", "", raw(`{"command":["bash","-lc","make test"]}`), []string{"make test"}},
		"plain argv is quoted":    {"", "", raw(`{"command":["rm","-rf","a b"]}`), []string{`'rm' '-rf' 'a b'`}},
		"title of an execute":     {"execute", "rm -rf /", nil, []string{"rm -rf /"}},
		"title with a prefix":     {"execute", "Run `rm -rf /`", nil, []string{"Run `rm -rf /`", "Run `rm -rf /", "rm -rf /"}},
		"title with a colon":      {"execute", "Bash: rm -rf /", nil, []string{"Bash: rm -rf /", "rm -rf /"}},
		"title is not a command":  {"edit", "rm -rf /", nil, nil},
		"input beats the title":   {"execute", "Run tests", raw(`{"command":"npm test"}`), []string{"npm test"}},
		"no input, no execute":    {"read", "Read x", nil, nil},
		"malformed input":         {"execute", "", raw(`not json`), nil},
		"command is not a string": {"", "", raw(`{"command":42}`), nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := toolCallCommand(tc.kind, tc.title, tc.raw)
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("toolCallCommand = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRefuseOptionPrefersRejectAndNeverAllows(t *testing.T) {
	mk := func(kinds ...string) acpPermissionRequest {
		var p acpPermissionRequest
		for i, k := range kinds {
			p.Options = append(p.Options, struct {
				OptionID string `json:"optionId"`
				Name     string `json:"name"`
				Kind     string `json:"kind"`
			}{OptionID: k + string(rune('0'+i)), Kind: k})
		}
		return p
	}
	if rec, _ := refuseOption(mk("allow_once", "reject_always", "reject_once")); rec.Decision != "reject_once" {
		t.Errorf("decision = %q, want reject_once", rec.Decision)
	}
	if rec, _ := refuseOption(mk("allow_once", "reject_always")); rec.Decision != "reject_always" {
		t.Errorf("decision = %q, want reject_always", rec.Decision)
	}
	rec, out := refuseOption(mk("allow_once", "allow_always"))
	if rec.Decision != "cancelled" || out["outcome"] != "cancelled" {
		t.Errorf("only allow options offered: got %+v %v, want cancelled (never an allow)", rec, out)
	}
}
