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
