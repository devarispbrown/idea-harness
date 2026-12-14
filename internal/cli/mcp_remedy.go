package cli

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// isConnectionError reports whether err is a failure to reach the daemon (as
// opposed to the daemon refusing a request): a refused or reset connection or a
// failed dial (isUnreachable), a connection cut mid-reply, or an error the CLI
// itself tagged daemon_unavailable.
func isConnectionError(err error) bool {
	var ce *cliError
	if errors.As(err, &ce) && ce.kind == kindDaemonUnavailable {
		return true
	}
	return isUnreachable(err) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

var backtickedRe = regexp.MustCompile("`([^`]+)`")

// mcpRemedyCommands lists the CLI commands that get out of a refusal: the
// daemon's own `remedies` on a 409, else the backticked `idea ...` commands its
// message names. The second source matters because most refusals are not 409s
// -- approving a change set whose review never completed answers 400 with the
// command in the prose -- so reading remedies alone would never fire for them.
// It mirrors daemon.remediesIn.
func mcpRemedyCommands(he *httpError) []string {
	var out []string
	seen := map[string]bool{}
	add := func(c string) {
		c = strings.TrimSpace(c)
		if strings.HasPrefix(c, "idea ") && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, r := range he.Remedies {
		add(r.CLI)
	}
	if len(out) == 0 && he.Status >= 400 && he.Status < 500 {
		for _, m := range backtickedRe.FindAllStringSubmatch(he.Message, -1) {
			add(m[1])
		}
	}
	return out
}

// mcpStep is one tool call that stands in for part of a CLI command.
type mcpStep struct {
	tool string
	call string
	tier mcpTier
}

func reviewCall(cs, verdict string, acceptFindings bool) mcpStep {
	c := fmt.Sprintf("review_change_set {change_set: %q, verdict: %q", cs, verdict)
	if acceptFindings {
		c += ", accept_findings: true"
	}
	return mcpStep{"review_change_set", c + "}", mcpTierJudgment}
}

func applyCall(cs string) mcpStep {
	return mcpStep{"apply_change_set", fmt.Sprintf("apply_change_set {change_set: %q}", cs), mcpTierApply}
}

// mcpToolSteps is the one mapping from a CLI command to the tool calls that do
// the same, shared by error remedies and next_step's hint. ok is false when no
// tool does it (a person must), the only case allowed to say so.
func mcpToolSteps(cli string) (steps []mcpStep, ok bool) {
	t := strings.Fields(cli)
	if len(t) < 2 || t[0] != "idea" {
		return nil, false
	}
	t = t[1:]
	isCS := func(s string) bool { return changeRefRe.MatchString(s) }
	switch {
	case len(t) == 1 && t[0] == "verify":
		return []mcpStep{{"verify", "verify", mcpTierJudgment}}, true
	case len(t) == 1 && t[0] == "status":
		return []mcpStep{{"status", "status", mcpTierRead}}, true
	case len(t) == 3 && t[0] == "review" && isCS(t[1]) && reviewVerbRe[t[2]] != "":
		return []mcpStep{reviewCall(t[1], reviewVerbRe[t[2]], false)}, true
	case len(t) == 2 && t[0] == "apply" && isCS(t[1]):
		return []mcpStep{applyCall(t[1])}, true
	case len(t) >= 2 && (t[0] == "approve" || t[0] == "reject") && isCS(t[1]):
		accept, apply, changes := false, false, false
		for _, f := range t[2:] {
			switch {
			case f == "--accept-findings" && t[0] == "approve":
				accept = true
			case f == "--apply" && t[0] == "approve":
				apply = true
			case f == "--changes" && t[0] == "reject":
				changes = true
			default:
				return nil, false // a flag that changes what it does: no exact tool call
			}
		}
		if t[0] == "reject" {
			v := "reject"
			if changes {
				v = "changes_requested"
			}
			return []mcpStep{reviewCall(t[1], v, false)}, true
		}
		steps = []mcpStep{reviewCall(t[1], "approve", accept)}
		if apply {
			steps = append(steps, applyCall(t[1]))
		}
		return steps, true
	}
	return nil, false
}

// mcpRemedyText turns a CLI command into a next step in this server's
// vocabulary: the tool calls that do the same where this tier offers them, and
// for any step it does not, the command for a person -- saying why. "No tool
// does this" is said only when mcpToolSteps has no mapping at all.
func mcpRemedyText(cli string, tier mcpTier) string {
	steps, ok := mcpToolSteps(cli)
	if !ok {
		return fmt.Sprintf("a person runs `%s` in a terminal (no tool does this)", cli)
	}
	var calls []string
	for _, s := range steps {
		if s.tier > tier {
			why := "this server is read-only"
			if s.tier == mcpTierApply {
				why = "start the server as `idea mcp --allow-apply` to enable it"
			}
			rest := fmt.Sprintf("a person runs `%s` in a terminal (%s is not enabled: %s)", cli, s.tool, why)
			if len(calls) == 0 {
				return rest
			}
			return "call " + strings.Join(calls, ", then call ") + ", then " + rest
		}
		calls = append(calls, s.call)
	}
	return "call " + strings.Join(calls, ", then call ")
}
