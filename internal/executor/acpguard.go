package executor

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/security"
)

// The command guard at the ACP boundary (security.CommandGuard).
//
// What the harness can actually intercept, per executor, is in
// docs/security-model.md ("Command guard"). For ACP there are two real
// points:
//
//   - session/request_permission: the agent asks before it runs a tool. The
//     harness is the one answering, so it can answer with the reject option
//     instead of allow_once. The command comes from the tool call's rawInput
//     (or its title). ACP carries no free-text reason in that answer, so the
//     reason is delivered as the agent's next prompt turn (refusalPrompt) and
//     recorded on the run.
//   - fs/write_text_file: the harness itself performs the write, so a write
//     into .git is refused with a JSON-RPC error that carries the reason.
//
// What it cannot intercept: a command the agent runs inside its own container
// without asking (an agent in an auto-approve/bypass mode never sends
// session/request_permission). The harness only hears about those from
// session/update after the fact; a command the guard would have refused is
// then recorded as "not_asked" so it is visible, but it has already run.

// acpGuardRefusalCap bounds how many refusal notes one run queues as
// follow-up prompt turns, so an agent that keeps retrying a refused command
// cannot turn the run into an endless loop of turns.
const acpGuardRefusalCap = 5

// acpGuardCommandMax bounds the command text kept on a record or event.
const acpGuardCommandMax = 400

func (e *ACPExecutor) guard() security.CommandGuard {
	return security.CommandGuard{WorkDir: acpWorkDir}
}

// toolCallCommand extracts the shell command a tool call is about to run,
// or "" when it names none. rawInput is what the agent sent as the tool's
// input; most ACP agents put the command under "command" (a string or an
// argv array) or "cmd". An execute-kind call with no rawInput falls back to
// its title, which several agents set to the command itself.
func toolCallCommand(kind, title string, rawInput json.RawMessage) []string {
	var out []string
	if len(rawInput) > 0 {
		var m map[string]json.RawMessage
		if json.Unmarshal(rawInput, &m) == nil {
			for _, key := range []string{"command", "cmd", "script", "shell_command", "shellCommand", "commandLine", "command_line"} {
				if c := commandValue(m[key]); c != "" {
					out = append(out, c)
					// {"command": "rm", "args": ["-rf", "/"]}
					if extra := commandValue(m["args"]); extra != "" && (key == "command" || key == "cmd") {
						out = append(out, c+" "+extra)
					}
				}
			}
			if len(out) == 0 {
				if c := commandValue(m["args"]); c != "" {
					out = append(out, c)
				}
			}
		}
	}
	if len(out) == 0 && kind == "execute" && strings.TrimSpace(title) != "" {
		t := strings.TrimSpace(title)
		out = append(out, t)
		if u := strings.Trim(t, "`"); u != t {
			out = append(out, u)
		}
		// "Run rm -rf /", "Bash: rm -rf /", "Run `rm -rf /`".
		for _, verb := range []string{"run", "execute", "bash", "shell", "terminal", "command", "exec"} {
			if len(t) > len(verb)+1 && strings.EqualFold(t[:len(verb)], verb) && (t[len(verb)] == ' ' || t[len(verb)] == ':') {
				out = append(out, strings.Trim(strings.TrimLeft(t[len(verb)+1:], " "), "`"))
			}
		}
	}
	return out
}

// commandValue reads a rawInput command field: a string, or an argv array.
// An argv of the form [sh, -c, "script"] is the script; any other array is
// joined with each element quoted, so the guard sees the same words the
// agent's process would.
func commandValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []string
	if json.Unmarshal(raw, &arr) != nil || len(arr) == 0 {
		return ""
	}
	if len(arr) >= 3 && strings.HasPrefix(arr[1], "-") && strings.Contains(arr[1], "c") {
		switch b := arr[0]; b[strings.LastIndex(b, "/")+1:] {
		case "sh", "bash", "zsh", "dash", "ksh", "ash":
			return arr[2]
		}
	}
	q := make([]string, len(arr))
	for i, a := range arr {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

// guardToolCall judges a tool call and returns the first refusal.
func (e *ACPExecutor) guardToolCall(kind, title string, rawInput json.RawMessage) (security.CommandVerdict, string) {
	if e.opts.DisableGuard {
		return security.CommandVerdict{}, ""
	}
	g := e.guard()
	for _, c := range toolCallCommand(kind, title, rawInput) {
		if v := g.Check(c); v.Blocked {
			return v, c
		}
	}
	return security.CommandVerdict{}, ""
}

// guardCommandText redacts and bounds a command for the record.
func guardCommandText(c string) string {
	c = security.RedactCommand(strings.TrimSpace(c))
	if len(c) > acpGuardCommandMax {
		c = c[:acpGuardCommandMax] + "..."
	}
	return c
}

// refuseOption answers a permission request with a reject option:
// reject_once, else reject_always, else cancelled.
func refuseOption(p acpPermissionRequest) (domain.ACPPermission, map[string]string) {
	rec := domain.ACPPermission{ToolCallID: p.ToolCall.ToolCallID, Title: security.RedactCommand(p.ToolCall.Title), ToolKind: p.ToolCall.Kind, At: time.Now().UTC()}
	for _, kind := range []string{"reject_once", "reject_always"} {
		for _, o := range p.Options {
			if o.Kind == kind {
				rec.OptionID, rec.Decision = o.OptionID, kind
				return rec, map[string]string{"outcome": "selected", "optionId": o.OptionID}
			}
		}
	}
	rec.Decision = "cancelled"
	return rec, map[string]string{"outcome": "cancelled"}
}

// recordBlock keeps a refusal on the run: the permission log, the output
// tail, the live event stream, and (when steer is set) a note the agent
// receives as its next prompt turn.
func (a *acpAttempt) recordBlock(rec domain.ACPPermission, v security.CommandVerdict, command string, steer bool) {
	rec.DenyCode = domain.DenyCodeCommandBlocked
	rec.Rule = v.Rule
	rec.Command = guardCommandText(command)
	rec.Title = guardCommandText(rec.Title)
	a.mu.Lock()
	a.permissions = append(a.permissions, rec)
	queue := steer && !a.steerClosed && a.refusalCount < acpGuardRefusalCap
	if queue {
		a.refusalCount++
		a.refusals = append(a.refusals, fmt.Sprintf("- %s\n  %s", rec.Command, v.Reason))
	}
	if rec.Decision == "cancelled" && steer && !a.steerClosed {
		// The agent offered no reject option, so the answer was "cancelled":
		// a compliant agent ends its turn with stopReason cancelled. That is
		// the guard's doing, not an operator stop, so the run loop treats it
		// like an interrupted turn and delivers the refusal (see the prompt
		// loop in run). Past the refusal cap there is nothing to deliver and
		// the run ends with guardCancel's reason instead.
		a.interrupted = true
		a.guardCancel = true
	}
	a.mu.Unlock()
	a.out.addLine(fmt.Sprintf("command guard: refused (%s): %s", v.Rule, rec.Command))
	a.events.blocked(rec, security.RedactCommand(v.Reason))
}

// recordUnasked notes a command the guard would have refused that the agent
// ran without asking permission. It already ran; this only makes it visible.
func (a *acpAttempt) recordUnasked(toolCallID, title, kind string, v security.CommandVerdict, command string) {
	rec := domain.ACPPermission{ToolCallID: toolCallID, Title: security.RedactCommand(title), ToolKind: kind, Decision: "not_asked",
		Rule: v.Rule, Command: guardCommandText(command), At: time.Now().UTC()}
	a.mu.Lock()
	a.permissions = append(a.permissions, rec)
	a.mu.Unlock()
	a.out.addLine(fmt.Sprintf("command guard: the agent ran a command the guard would have refused (%s) without asking permission, so it could not be stopped: %s", v.Rule, rec.Command))
	a.events.unasked(rec, security.RedactCommand(v.Reason))
}

// takeRefusals returns and clears the queued refusal notes.
func (a *acpAttempt) takeRefusals() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.refusals
	a.refusals = nil
	return r
}

// refusalPrompt is the prompt turn a refusal becomes: ACP's permission answer
// has nowhere to put the reason, so it is said here.
func refusalPrompt(refusals []string) string {
	return "The idea-harness command guard refused " + plural(len(refusals), "tool call") + " you asked to run. " +
		"Nothing below ran. Do not retry it; if the task still needs doing, use a safer approach that stays inside " + acpWorkDir +
		", and otherwise carry on or finish.\n\n" + strings.Join(refusals, "\n")
}

// offers reports whether the request offers an option of that kind.
func offers(p acpPermissionRequest, kind string) bool {
	for _, o := range p.Options {
		if o.Kind == kind {
			return true
		}
	}
	return false
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (m *acpEvents) blocked(rec domain.ACPPermission, reason string) {
	if m == nil {
		return
	}
	m.flushMessage()
	title := "Refused: " + firstNonEmpty(rec.Command, rec.Title, rec.ToolCallID, "a tool call")
	m.emit(domain.RunEvent{Kind: domain.RunEventPermission, Title: title, Detail: reason, ToolCallID: rec.ToolCallID,
		ToolKind: rec.ToolKind, Status: "blocked", Source: domain.RunEventSourceHarness})
}

func (m *acpEvents) unasked(rec domain.ACPPermission, reason string) {
	if m == nil {
		return
	}
	m.flushMessage()
	title := "Ran without asking: " + firstNonEmpty(rec.Command, rec.Title, rec.ToolCallID, "a tool call")
	m.emit(domain.RunEvent{Kind: domain.RunEventPermission, Title: title, Detail: reason, ToolCallID: rec.ToolCallID,
		ToolKind: rec.ToolKind, Status: "not_asked", Source: domain.RunEventSourceHarness})
}

// guardWrite judges an fs/write_text_file path: a write into .git (hooks,
// config, refs) is refused. The path is judged as `tee <path>` so it goes
// through the same write-target rule a shell command would.
func (e *ACPExecutor) guardWrite(p string) (security.CommandVerdict, string) {
	if e.opts.DisableGuard {
		return security.CommandVerdict{}, ""
	}
	return e.guard().Check("tee " + shellQuote(p)), p
}

// noteToolCall remembers what a tool call is (its input arrives on
// tool_call and sometimes on tool_call_update), and reports a command the
// guard would have refused that finished without ever being offered to
// session/request_permission.
func (a *acpAttempt) noteToolCall(update, id, title, kind, status string, raw json.RawMessage) {
	if id == "" || (update != "tool_call" && update != "tool_call_update") {
		return
	}
	a.mu.Lock()
	c := a.calls[id]
	if title != "" {
		c.title = title
	}
	if kind != "" {
		c.kind = kind
	}
	if len(raw) > 0 && string(raw) != "null" {
		c.rawInput = raw
	}
	a.calls[id] = c
	report := a.guardOn && update == "tool_call_update" && (status == "completed" || status == "failed") && !a.asked[id] && !a.noted[id]
	if report {
		a.noted[id] = true
	}
	a.mu.Unlock()
	if !report {
		return
	}
	g := security.CommandGuard{WorkDir: acpWorkDir}
	for _, command := range toolCallCommand(c.kind, c.title, c.rawInput) {
		if v := g.Check(command); v.Blocked {
			a.recordUnasked(id, c.title, c.kind, v, command)
			return
		}
	}
}
