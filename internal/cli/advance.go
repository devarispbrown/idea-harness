package cli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

type cliTask struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	Title     string `json:"title"`
	Statement string `json:"statement"`
	Status    string `json:"status"`
	Priority  string `json:"priority"`
	// RequirementIDs/DependsOn mirror domain.Task's own fields (ICP re-run
	// gap: the API has always returned both, but this DTO dropped them
	// silently, so `idea tasks --json` -- the one surface a plan-editing
	// script has, since there is no CLI verb for add/merge/split/depends-on/
	// reorder -- could not see a task's requirement traceability or
	// dependencies at all, and a caller had to fall back to raw HTTP).
	RequirementIDs []string `json:"requirement_ids"`
	DependsOn      []string `json:"depends_on"`
	// EnvVars are the environment variables the planner declared this task's
	// code reads (see `idea env`).
	EnvVars []cliEnvVar `json:"env_vars,omitempty"`
}

// cliEnvVar mirrors domain.EnvVar: one environment variable a task needs,
// with how to obtain it and where.
type cliEnvVar struct {
	Name string `json:"name"`
	How  string `json:"how"`
	URL  string `json:"url,omitempty"`
}

// resolveInitiative returns the initiative id (args[0] or the newest).
// errNoInitiatives is an absence, not a failure. It has to be distinguishable
// from a transport or store error, because they reached callers through the
// same error value: `idea doctor` rendered an unreadable store as
// "graph audit: no initiative yet — nothing to audit" and reported
// "all checks passed", while every other command exited 1 on the same state.
var errNoInitiatives error = &cliError{kind: kindNotFound, err: errors.New("no initiatives yet; run `idea new` first")}

func resolveInitiative(c *client, projectID string, args []string) (string, error) {
	var inis []cliInitiative
	if err := c.do("GET", "/api/v1/projects/"+projectID+"/initiatives", nil, &inis); err != nil {
		return "", err
	}
	if len(inis) == 0 {
		return "", errNoInitiatives
	}
	if len(args) > 0 {
		// Validated, not trusted. This returned args[0] unchecked, so every
		// reference-taking command accepted a garbage id and produced whatever
		// downstream 404 that endpoint happened to give -- and `docs/cli.md`
		// promises that an unknown argument is an error. The list is already in
		// hand, initiatives have no human id and no prefix form, and
		// ListInitiatives is project-scoped and unpaginated, so membership is
		// the whole of the question.
		for _, ini := range inis {
			if ini.ID == args[0] {
				return ini.ID, nil
			}
		}
		// A unique prefix of at least 6 characters, the short id `idea status`
		// prints (docs/cli.md uses one). Only the full 32-character id
		// worked, while no human-facing output showed it (UX pass 2026-12).
		if len(args[0]) >= 6 {
			var hits []string
			for _, ini := range inis {
				if strings.HasPrefix(ini.ID, args[0]) {
					hits = append(hits, ini.ID)
				}
			}
			switch len(hits) {
			case 1:
				return hits[0], nil
			case 0:
			default:
				return "", usageErrorf("%q matches %d initiatives; give more of the id", args[0], len(hits))
			}
		}
		return "", errorf(kindNotFound, "no initiative matching %q; `idea status <id>` takes the id `idea status` prints, or a unique prefix of it", args[0])
	}
	// The newest, which is what docs/cli.md promises: ListInitiatives is
	// ORDER BY created_at ASC, so the last row is the most recently created.
	return inis[len(inis)-1].ID, nil
}

// cmdAdvance launches the M2 Design → Execution Plan pipeline.
func cmdAdvance(a cmdArgs, stdout, stderr io.Writer) error {
	positional := a.positional
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, positional)
	if err != nil {
		return err
	}
	var out map[string]string
	if err := c.do("POST", initiativeResource(projectID, iniID, "advance"), nil, &out); err != nil {
		return err
	}
	fmt.Fprintln(stdout, ok("✓ advance started")+" "+code(iniID))
	opID := out["operation_id"]
	if opID != "" {
		fmt.Fprintln(stdout, muted("cancel with: ")+bold("idea cancel "+opID))
	}
	if a.has("--wait") {
		if err := waitIfRequested(a, c, projectID, iniID, opID, stdout); err != nil {
			return err
		}
		fmt.Fprintln(stdout, ok("✓ done"))
		return nil
	}
	fmt.Fprintln(stdout, muted("watch progress: ")+bold("idea watch"))
	return nil
}

// cmdPlan renders the execution plan artifact. The plan is a markdown
// artifact, so there is no JSON rendering of it: --json is rejected rather than
// silently ignored, and the error names the command that does answer in JSON.
func cmdPlan(a cmdArgs, stdout, stderr io.Writer) error {
	// plan declares --json in its spec so dispatch accepts it and this message
	// is what the user gets, rather than the parser's generic "unknown flag".
	if a.has("--json") {
		return usageErrorf("--json is not supported for plan (the execution plan is a markdown artifact); use `idea show tasks --json`")
	}
	return cmdExport(cmdArgs{positional: append([]string{"execution_plan"}, a.positional...)}, stdout, stderr)
}

// cmdTasks lists the ordered execution-plan tasks.
func cmdTasks(a cmdArgs, stdout, stderr io.Writer) error {
	positional, flags := a.positional, a.flags
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, positional)
	if err != nil {
		return err
	}
	var tasks []cliTask
	if err := c.do("GET", initiativeResource(projectID, iniID, "tasks"), nil, &tasks); err != nil {
		return err
	}
	if flags.has("--json") {
		return dumpJSON(stdout, tasks)
	}
	if len(tasks) == 0 {
		fmt.Fprintln(stdout, muted("No tasks yet — run `idea run`."))
		return nil
	}
	// Map each task to the change set it produced (if any), so the list shows a
	// slice's build outcome — CHG-n applied, rejected, awaiting review — rather
	// than only its position in the plan. A task with several change sets shows
	// the first one the API returned, matching the order `idea changes` uses.
	// A task rebuilt after a rejection has several; show its NEWEST, not the
	// long-superseded first one.
	csByTask := map[string]cliChangeSet{}
	var changes []cliChangeSet
	if err := c.do("GET", initiativeResource(projectID, iniID, "change-sets"), nil, &changes); err == nil {
		csByTask = newestChangeSetByTask(changes)
	}
	fmt.Fprintln(stdout, heading("Execution Plan Tasks"))
	for _, t := range tasks {
		line := fmt.Sprintf("  %s [%s] %s", code(t.Code), t.Priority, t.Title)
		if cs, ok := csByTask[t.ID]; ok {
			line += "  " + code(cs.HumanID) + " " + muted(changeSetReviewStatusLabel(cs))
		}
		fmt.Fprintln(stdout, line+"  "+taskStatusLabel(t.Status))
	}
	return nil
}

// taskStatusLabel renders a TaskStatus as a short, colored word: done reads
// green, blocked red, cancelled dim, and proposed/ready muted so the eye lands
// on the two that mean "work remains" vs "work is stuck" vs "work is done".
func taskStatusLabel(status string) string {
	switch status {
	case "done":
		return ok("done")
	case "blocked":
		return errText("blocked")
	case "cancelled":
		return dim("cancelled")
	default: // proposed, ready
		return muted(status)
	}
}

type idCode struct {
	ID    string `json:"id"`
	Code  string `json:"code"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// HumanID is a change set's CHG-n (change sets have no `code`).
	HumanID string `json:"human_id"`
}

// resolveObjectID resolves an object reference (code or id) to its id.
func resolveObjectID(c *client, projectID, iniID, typ, ref string) (string, error) {
	endpoint := ""
	switch typ {
	case "requirement":
		endpoint = initiativeResource(projectID, iniID, "requirements")
	case "decision":
		endpoint = initiativeResource(projectID, iniID, "decisions")
	case "task":
		endpoint = initiativeResource(projectID, iniID, "tasks")
	case "artifact":
		endpoint = initiativeResource(projectID, iniID, "artifacts")
	case "context_doc":
		endpoint = initiativeResource(projectID, iniID, "docs")
	case "quality_result":
		// A dimension name ("docs_completeness") resolves to its latest
		// result; anything else is taken as a result id.
		var sc cliScorecard
		if err := c.do("GET", initiativeResource(projectID, iniID, "quality"), nil, &sc); err != nil {
			return "", err
		}
		for _, d := range sc.Dimensions {
			if d.Dimension == ref {
				if d.Result == nil {
					return "", errorf(kindNotFound, "%s has never been measured (`idea run` measures it)", ref)
				}
				return d.Result.ID, nil
			}
		}
		return ref, nil
	case "objective":
		endpoint = initiativeResource(projectID, iniID, "objectives")
	case "metric":
		endpoint = initiativeResource(projectID, iniID, "metrics")
	case "change_set":
		endpoint = initiativeResource(projectID, iniID, "change-sets")
	default:
		return ref, nil // run/assertion/etc: treat ref as the id
	}
	var list []idCode
	if err := c.do("GET", endpoint, nil, &list); err != nil {
		return "", err
	}
	for _, o := range list {
		if o.ID == ref || o.Code == ref || o.Kind == ref || o.Title == ref ||
			(o.Code != "" && strings.EqualFold(o.Code, ref)) || (o.HumanID != "" && strings.EqualFold(o.HumanID, ref)) {
			return o.ID, nil
		}
	}
	return "", errorf(kindNotFound, "no %s matching %q", typ, ref)
}

type cliWhyItem struct {
	EdgeType  string `json:"edge_type"`
	FromType  string `json:"from_type"`
	FromID    string `json:"from_id"`
	FromLabel string `json:"from_label"`
	ToType    string `json:"to_type"`
	ToID      string `json:"to_id"`
	ToLabel   string `json:"to_label"`
}

type cliImpactItem struct {
	cliWhyItem
	Staleness string `json:"staleness"`
}

func cmdWhy(a cmdArgs, stdout, stderr io.Writer) error { return runTraceCmd("why", a, stdout) }
func cmdImpact(a cmdArgs, stdout, stderr io.Writer) error {
	return runTraceCmd("impact", a, stdout)
}

// cmdTrace renders both provenance (why) and dependents (impact) for a node.
func cmdTrace(a cmdArgs, stdout, stderr io.Writer) error {
	positional, flags := a.positional, a.flags
	if len(positional) < 2 {
		return usageErrorf("usage: idea trace <requirement|task|decision|artifact|assertion|context_doc|quality_result|objective|metric|change_set> <code-or-id>")
	}
	// trace is two queries. Rendered for a human they are two sections; as JSON
	// they have to be one document — printing why's array and then impact's
	// would emit two concatenated values that no parser accepts.
	if flags.has("--json") {
		why, err := fetchTrace("why", positional)
		if err != nil {
			return err
		}
		impact, err := fetchTrace("impact", positional)
		if err != nil {
			return err
		}
		return dumpJSON(stdout, map[string]any{"why": why, "impact": impact})
	}
	if err := runTraceCmd("why", a, stdout); err != nil {
		return err
	}
	fmt.Fprintln(stdout)
	return runTraceCmd("impact", a, stdout)
}

// cmdDiff renders the structured requirement/decision diff.
func cmdDiff(a cmdArgs, stdout, stderr io.Writer) error {
	positional, flags := a.positional, a.flags
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, positional)
	if err != nil {
		return err
	}
	var d struct {
		Requirements struct {
			Added   []cliRequirement `json:"added"`
			Removed []cliRequirement `json:"removed"`
		} `json:"requirements"`
		Decisions struct {
			Open       []cliDecision `json:"open"`
			Decided    []cliDecision `json:"decided"`
			Superseded []cliDecision `json:"superseded"`
		} `json:"decisions"`
	}
	if err := c.do("GET", initiativeResource(projectID, iniID, "diff"), nil, &d); err != nil {
		return err
	}
	if flags.has("--json") {
		return dumpJSON(stdout, d)
	}
	fmt.Fprintln(stdout, heading("Semantic Diff"))
	fmt.Fprintln(stdout, bold("Requirements added")+": "+fmt.Sprint(len(d.Requirements.Added)))
	for _, r := range d.Requirements.Added {
		fmt.Fprintf(stdout, "  + %s %s\n", code(r.Code), r.Statement)
	}
	fmt.Fprintln(stdout, bold("Requirements removed")+": "+fmt.Sprint(len(d.Requirements.Removed)))
	for _, r := range d.Requirements.Removed {
		fmt.Fprintf(stdout, "  - %s %s\n", code(r.Code), r.Statement)
	}
	fmt.Fprintln(stdout, bold("Decisions")+fmt.Sprintf(": %d open · %d decided · %d superseded", len(d.Decisions.Open), len(d.Decisions.Decided), len(d.Decisions.Superseded)))
	for _, x := range d.Decisions.Superseded {
		fmt.Fprintf(stdout, "  ~ %s %s\n", code(x.Code), x.Question)
	}
	return nil
}

// fetchTrace resolves the target and returns the raw why/impact edges for it,
// so cmdTrace can combine both into one JSON document. positional is the
// already-parsed argument list: type, reference, and an optional initiative.
func fetchTrace(mode string, positional []string) (any, error) {
	typ, ref := positional[0], positional[1]
	c, projectID, err := connect()
	if err != nil {
		return nil, err
	}
	iniID, err := resolveInitiative(c, projectID, positional[2:])
	if err != nil {
		return nil, err
	}
	return queryTrace(c, projectID, iniID, mode, typ, ref)
}

// queryTrace resolves typ/ref within an initiative and returns its why
// ([]cliWhyItem) or impact ([]cliImpactItem) edges. Shared by `idea trace
// --json` and the MCP server's why/impact/trace tools, so the two cannot
// resolve a reference differently.
func queryTrace(c *client, projectID, iniID, mode, typ, ref string) (any, error) {
	objID, err := resolveObjectID(c, projectID, iniID, typ, ref)
	if err != nil {
		return nil, err
	}
	// Query values are user-supplied refs; `idea why assertion 'x&type=task'`
	// used to rewrite the query by concatenation.
	q := url.Values{"type": {typ}, "id": {objID}}
	u := initiativeResource(projectID, iniID, mode) + "?" + q.Encode()
	if mode == "why" {
		var items []cliWhyItem
		if err := c.do("GET", u, nil, &items); err != nil {
			return nil, err
		}
		return items, nil
	}
	var items []cliImpactItem
	if err := c.do("GET", u, nil, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func runTraceCmd(mode string, a cmdArgs, stdout io.Writer) error {
	// why/impact/trace take two positionals of their own before the optional
	// initiative reference, so the flags come off first and the remainder is
	// sliced by position.
	positional, flags := a.positional, a.flags
	if len(positional) < 2 {
		return usageErrorf("usage: idea %s <requirement|task|decision|artifact|assertion|context_doc|quality_result|objective|metric|change_set> <code-or-id>", mode)
	}
	typ, ref := positional[0], positional[1]
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, positional[2:])
	if err != nil {
		return err
	}
	objID, err := resolveObjectID(c, projectID, iniID, typ, ref)
	if err != nil {
		return err
	}
	// Query values are user-supplied refs; `idea why assertion 'x&type=task'`
	// used to rewrite the query by concatenation.
	q := url.Values{"type": {typ}, "id": {objID}}
	u := initiativeResource(projectID, iniID, mode) + "?" + q.Encode()
	if mode == "why" {
		var items []cliWhyItem
		if err := c.do("GET", u, nil, &items); err != nil {
			return err
		}
		if flags.has("--json") {
			return dumpJSON(stdout, items)
		}
		if len(items) == 0 {
			fmt.Fprintln(stdout, muted("No provenance edges found."))
			return nil
		}
		fmt.Fprintln(stdout, heading("Why "+code(ref)))
		for _, it := range items {
			fmt.Fprintf(stdout, "  %s —%s→ %s\n", it.FromLabel, it.EdgeType, it.ToLabel)
		}
		return nil
	}
	var items []cliImpactItem
	if err := c.do("GET", u, nil, &items); err != nil {
		return err
	}
	if flags.has("--json") {
		return dumpJSON(stdout, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, muted("No dependents found."))
		return nil
	}
	fmt.Fprintln(stdout, heading("Impact "+code(ref)))
	for _, it := range items {
		fmt.Fprintf(stdout, "  %s [%s] via %s\n", it.FromLabel, it.Staleness, it.EdgeType)
	}
	return nil
}
