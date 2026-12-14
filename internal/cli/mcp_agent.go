package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/mcp"
)

// Agent ergonomics for the MCP tools, after Anthropic's "Writing tools for
// agents": a response_format switch so a result carries what the next decision
// needs and not everything the daemon knows, bounded result sizes that say how
// to fetch the rest, and errors that always end in a next step.

// ---------- response_format, limit, offset ----------

const (
	mcpFormatConcise  = "concise"
	mcpFormatDetailed = "detailed"

	// mcpDefaultLimit and mcpMaxLimit bound how many items a list tool returns
	// in one call. 50 covers a typical plan; 200 is the ceiling so a runaway
	// list cannot fill a model's context.
	mcpDefaultLimit = 50
	mcpMaxLimit     = 200

	// mcpConciseBodyBytes / mcpDetailedBodyBytes bound a markdown artifact in
	// show_prd. The whole body is always one resource read away.
	mcpConciseBodyBytes  = 64 << 10
	mcpDetailedBodyBytes = 256 << 10

	// mcpConcisePatchBytes bounds show_change_set's patch in concise mode;
	// detailed uses mcpMaxPatchBytes.
	mcpConcisePatchBytes = 16 << 10
)

var mcpFormatProp = map[string]any{
	"type": "string",
	"enum": []string{mcpFormatConcise, mcpFormatDetailed},
	"description": `"concise" (default): the fields needed to decide the next step plus ids to fetch more. ` +
		`"detailed": every field the daemon holds, and larger size limits. Start concise; ask for detailed only for the item you are about to act on.`,
}

var mcpLimitProp = map[string]any{
	"type":        "integer",
	"minimum":     1,
	"maximum":     mcpMaxLimit,
	"description": fmt.Sprintf("Most items to return (default %d, max %d). When more exist, the result says how many and the offset to use next.", mcpDefaultLimit, mcpMaxLimit),
}

var mcpOffsetProp = map[string]any{
	"type":        "integer",
	"minimum":     0,
	"maximum":     mcpMaxOffset,
	"description": "How many items to skip, to page past a truncated result. Use the offset the previous result named.",
}

// withPaging adds response_format, limit and offset to a list tool's schema.
func withPaging(props map[string]any) map[string]any {
	props["response_format"] = mcpFormatProp
	props["limit"] = mcpLimitProp
	props["offset"] = mcpOffsetProp
	return props
}

func (a mcpArgs) detailed() bool { return a.ResponseFormat == mcpFormatDetailed }

// mcpMaxOffset keeps offset inside what an int and a sane list can hold.
const mcpMaxOffset = 1_000_000

// normalizePaging validates limit and offset as whole numbers in range and
// fills a.Limit and a.Offset. A bad value is a usage error that says what is
// allowed, not a decode failure.
func (a *mcpArgs) normalizePaging() error {
	whole := func(name string, n *json.Number, lo, hi int) (*int, error) {
		if n == nil {
			return nil, nil
		}
		f, err := n.Float64()
		if err != nil || f != math.Trunc(f) || f < float64(lo) || f > float64(hi) {
			return nil, &mcpUsageError{
				Msg:  fmt.Sprintf("%s must be a whole number from %d to %d, got %s", name, lo, hi, n.String()),
				Hint: fmt.Sprintf("call again with %s as a whole number from %d to %d, or omit it.", name, lo, hi),
			}
		}
		v := int(f)
		return &v, nil
	}
	var err error
	if a.Limit, err = whole("limit", a.LimitRaw, 1, mcpMaxLimit); err != nil {
		return err
	}
	a.Offset, err = whole("offset", a.OffsetRaw, 0, mcpMaxOffset)
	return err
}

// page applies limit/offset to n items and returns the [lo, hi) window plus a
// note for the model when the window is not everything. tool names the tool to
// call again.
func mcpPage(a mcpArgs, tool string, n int) (lo, hi int, note string) {
	limit := mcpDefaultLimit
	if a.Limit != nil {
		limit = min(max(*a.Limit, 1), mcpMaxLimit)
	}
	lo = 0
	if a.Offset != nil {
		lo = max(*a.Offset, 0)
	}
	if lo > n {
		lo = n
	}
	hi = min(lo+limit, n)
	switch {
	case lo == 0 && hi == n:
		return lo, hi, ""
	case lo >= n:
		return lo, hi, fmt.Sprintf("offset %d is past the end: there are %d item(s); call %s with offset 0.", *a.Offset, n, tool)
	case hi < n:
		return lo, hi, fmt.Sprintf("showing %d-%d of %d; call %s again with offset %d for the next page (limit up to %d).", lo+1, hi, n, tool, hi, mcpMaxLimit)
	default:
		return lo, hi, fmt.Sprintf("showing %d-%d of %d (the last page).", lo+1, hi, n)
	}
}

// mcpAppendNote adds a paging note on its own line, bracketed so a model reads
// it as a note about the result rather than a row of it.
func mcpAppendNote(b *strings.Builder, note string) {
	if note != "" {
		b.WriteString("[" + note + "]\n")
	}
}

// mcpPick keeps only the named top-level keys of each item, in concise mode.
// Items round-trip through JSON so the keys are the API's own names.
func mcpPick(items any, keys ...string) []map[string]any {
	raw, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	var all []map[string]any
	if json.Unmarshal(raw, &all) != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(all))
	for _, it := range all {
		keep := map[string]any{}
		for _, k := range keys {
			if v, ok := it[k]; ok {
				keep[k] = v
			}
		}
		out = append(out, keep)
	}
	return out
}

// mcpClip bounds s to max bytes on a rune boundary, reporting whether it cut.
func mcpClip(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := max
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// mcpKiBCeil is n bytes in KiB, rounded up, so "cut at 64 KiB of N KiB" never
// reads N equal to the cut when the text is a little over it.
func mcpKiBCeil(n int) int { return (n + 1023) >> 10 }

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// ---------- actionable errors ----------

// mcpUsageError is an error a handler raised about its own arguments; Hint is
// the next step.
type mcpUsageError struct {
	Msg  string
	Hint string
}

func (e *mcpUsageError) Error() string { return e.Msg }

// mcpToolHints is, per tool, what to do when a call fails because a reference
// did not resolve or a precondition was not met: which tool lists the valid
// values, or which tool to look at. Every tool has an entry (a test holds it).
var mcpToolHints = map[string]string{
	"list_initiatives":  "Check the project is registered (`idea init` in the project directory) and retry.",
	"status":            "Call list_initiatives for valid initiative ids, or omit initiative to use the newest.",
	"next_step":         "Call list_initiatives for valid initiative ids, or omit initiative to use the newest.",
	"show_prd":          `Call status to see which artifacts exist; kind is one of prd, execution_plan, technical_design, design_spec, verification_plan, threat_model, idea_brief, research_brief.`,
	"list_tasks":        "Call status: tasks exist only once the execution plan is drafted. Call list_initiatives for valid initiative ids.",
	"list_findings":     "Call list_initiatives for valid initiative ids, or status to see whether a review has run.",
	"list_questions":    "Call list_initiatives for valid initiative ids, or status to see whether the initiative has framed questions yet.",
	"list_decisions":    "Call list_initiatives for valid initiative ids, or status to see whether the initiative has decisions yet.",
	"why":               "Call gaps or list_tasks / list_decisions to find valid codes (REQ-n, TASK-n, DEC-n); type must be one of requirement, task, decision, artifact, assertion, context_doc, objective, metric, change_set.",
	"impact":            "Call gaps or list_tasks / list_decisions to find valid codes (REQ-n, TASK-n, DEC-n); type must be one of requirement, task, decision, artifact, assertion, context_doc, objective, metric, change_set.",
	"trace":             "Call gaps or list_tasks / list_decisions to find valid codes (REQ-n, TASK-n, DEC-n); type must be one of requirement, task, decision, artifact, assertion, context_doc, objective, metric, change_set.",
	"gaps":              "Call list_initiatives for valid initiative ids; omit kind to see every gap kind.",
	"changed":           "Call list_initiatives for valid initiative ids.",
	"list_change_sets":  "Call list_initiatives for valid initiative ids, or status to see whether any change set exists yet.",
	"show_change_set":   "Call list_change_sets for valid change set ids (CHG-n).",
	"get_operation":     "operation_id comes from new_initiative, review_change_set (rerun), apply_change_set or revert_change_set; call status if you no longer have it.",
	"list_objectives":   "Call list_initiatives for valid initiative ids. Objectives need `experimental.outcomes` in harness.yaml.",
	"list_metrics":      "Call list_initiatives for valid initiative ids. Metrics need `experimental.outcomes` in harness.yaml.",
	"new_initiative":    "Call list_initiatives: from must be an existing initiative id, and idea must be non-empty.",
	"answer_question":   "Call list_questions for valid question refs and open ones.",
	"resolve_decision":  "Call list_decisions for valid decision codes and option numbers.",
	"review_change_set": "Call list_change_sets for valid change set ids and show_change_set / list_findings to see why a verdict is refused.",
	"record_metric":     "Call list_metrics for valid metric codes (MET-n); metric and a numeric value are both required.",
	"verify":            "Call status to see where the initiative is; requirement must be a code such as REQ-1 (list_tasks shows requirement links).",
	"apply_change_set":  "Call list_change_sets: only an approved (or reverted) change set applies; review_change_set approves one.",
	"revert_change_set": "Call list_change_sets: only an applied change set can be reverted.",
}

var (
	noProjectRe  = regexp.MustCompile(`(?i)no project registered|not a registered project|run .idea init`)
	changeRefRe  = regexp.MustCompile(`^CHG-\d+$`)
	reviewVerbRe = map[string]string{"rerun": "rerun", "approve": "approve", "reject": "reject"}
)

// mcpActionable returns err with a "Next:" step appended, unless one is there
// already. It is the one place an MCP tool error is finished, so "every error
// tells the agent what to do next" is a property of the wrapper, not of 25
// handlers. tier decides whether a remedy may be offered as a tool call.
func mcpActionable(tool string, tier mcpTier, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "\nNext:") {
		return err
	}
	return errors.New(msg + "\nNext: " + mcpNextForError(tool, tier, err))
}

func mcpNextForError(tool string, tier mcpTier, err error) string {
	var ue *mcpUsageError
	if errors.As(err, &ue) {
		return ue.Hint
	}
	var he *httpError
	if errors.As(err, &he) {
		if cmds := mcpRemedyCommands(he); len(cmds) > 0 {
			var parts []string
			for _, c := range cmds {
				parts = append(parts, mcpRemedyText(c, tier))
			}
			return "the daemon names these ways forward: " + strings.Join(parts, "; or ") + "."
		}
		switch {
		case noProjectRe.MatchString(he.Message):
			return "run `idea init` in the project directory (or start the server with `idea mcp --dir <project>`), then retry."
		case he.Status == http.StatusNotFound:
			return mcpToolHints[tool]
		case he.Status == http.StatusConflict:
			return mcpToolHints[tool] + " status or next_step shows what the initiative is waiting on."
		case he.Status == http.StatusUnprocessableEntity:
			return "fix the file the message names (harness.yaml), run `idea doctor` to confirm, then retry."
		case he.Status >= 500:
			return "the daemon failed on its side: retry once; if it persists run `idea doctor` in a terminal."
		}
		return mcpToolHints[tool]
	}
	if noProjectRe.MatchString(err.Error()) {
		return "run `idea init` in the project directory (or start the server with `idea mcp --dir <project>`), then retry."
	}
	if isConnectionError(err) {
		return "the daemon is not reachable: run `idea doctor` in a terminal to see why (a retry will auto-start it), then call this tool again."
	}
	if h, ok := mcpToolHints[tool]; ok {
		return h
	}
	return "call status or next_step to see where the initiative stands."
}

// withActionableErrors wraps every handler so its errors end in a next step.
func withActionableErrors(tools []mcpToolDef, tier mcpTier) []mcpToolDef {
	for i := range tools {
		name, h := tools[i].Name, tools[i].Handler
		tools[i].Handler = func(ctx context.Context, raw json.RawMessage) (mcp.Result, error) {
			r, err := h(ctx, raw)
			if err != nil {
				return r, mcpActionable(name, tier, err)
			}
			return r, nil
		}
	}
	return tools
}
