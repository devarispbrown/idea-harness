package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// Milestone 10, slice S6: the CLI is consolidated to a short list of
// top-level commands. This file is the whole policy.
//
//   - baseCommands (cli.go) is still the complete table, so every old command
//     dispatches exactly as before and docs/cli.md documents all of them.
//   - commands() below hides every row that is not one of helpTokens from
//     `idea help`, and tags the deferred features with the experimental flag
//     that brings them back.
//   - deprecations names, for each old command, the command that replaced it.
//     Running the old name prints that one line on stderr and then behaves
//     exactly as it did (stdout and exit code untouched).

// helpTokens are the top-level commands `idea help` lists by default. The
// count is asserted in TestHelpGolden (AC-13: 27 or fewer).
var helpTokens = map[string]bool{
	// the loop
	"init": true, "new": true, "run": true, "watch": true, "status": true,
	"inbox": true, "resolve": true, "approve": true, "reject": true,
	"verify": true, "revert": true, "release": true, "pr": true,
	// look at things
	"show": true, "trace": true, "gaps": true,
	// set up
	"setup": true, "config": true, "doctor": true, "channel": true, "ui": true, "mcp": true,
	// steer a run
	"steer": true, "cancel": true,
	// meta
	"version": true, "help": true,
}

// experimentalToken maps a command that is not in default help to the flag
// that lists it again. The command works either way.
var experimentalToken = map[string]string{
	"objectives": config.ExpOutcomes, "objective": config.ExpOutcomes,
	"metrics": config.ExpOutcomes, "metric": config.ExpOutcomes,
	"capture": config.ExpCapture,
	"remote":  config.ExpRemote,
	"runs":    config.ExpOpenHands,
}

// experimentalSubRow gates a documentation row of a command that is itself
// always listed: `ui pair` is experimental, `ui` is not.
var experimentalSubRow = map[string]string{
	"ui pair": config.ExpPairing, "ui sessions": config.ExpPairing,
	"channel telegram": config.ExpChannels, "channel email": config.ExpChannels,
}

// hiddenSubRow keeps a deprecated spelling out of the help of a command that
// is listed.
var hiddenSubRow = map[string]bool{"run events": true, "executors setup": true}

// deprecations maps an old command to what replaced it. The text after "idea"
// is printed as the replacement. Commands with an argument-dependent answer
// (verify, review, run events, executors setup) are in deprecationNote.
var deprecations = map[string]string{
	"next": "run", "advance": "run", "execute": "run", "retry": "run --retry",
	"changed":   "status --changed",
	"decisions": "inbox --kind decisions", "questions": "inbox --kind questions",
	"triage": "inbox --kind triage", "reviews": "inbox --kind reviews",
	"answer": "resolve", "reopen-decision": "resolve --reopen",
	"accept-recommendations": "resolve --accept-all",
	"disposition":            "resolve", "assumption": "resolve",
	"approve-plan": "approve PLAN", "apply": "approve CHG-n --apply",
	"revise": "reject PRD", "revise-plan": "reject PLAN",
	"prd": "show prd", "plan": "show plan", "tasks": "show tasks",
	"explain": "show explain", "diff": "show diff",
	"change": "show change", "changes": "show change",
	"export": "show --export",
	"why":    "trace", "impact": "trace",
	"risk":  "gaps --risk",
	"logs":  "watch --log",
	"model": "setup model", "key": "setup key", "env": "setup env",
}

func note(old, repl string) string {
	return fmt.Sprintf("note: 'idea %s' is now 'idea %s'", old, repl)
}

// deprecationNote is the one line an old command prints, or "" when the
// invocation is not a deprecated spelling.
func deprecationNote(cmd string, a cmdArgs) string {
	switch cmd {
	case "verify":
		// verify <REQ> --pass|--fail|--waive is current; the bare gate is `run`.
		if !a.has("--pass") && !a.has("--fail") && !a.has("--waive") {
			return note("verify", "run") + " (runs every remaining step, not only the gate)"
		}
		return ""
	case "review":
		switch a.arg(1) {
		case "approve", "approved":
			return note("review", "approve CHG-n") + " (under autopilot the driver applies it; otherwise add --apply)"
		case "reject", "rejected", "changes_requested":
			return note("review", "reject CHG-n")
		}
		return ""
	case "run":
		if a.sub == "events" {
			return note("run events", "watch --events")
		}
		return ""
	case "next":
		if a.has("--until-human") {
			return note("next --until-human", "run --until-done")
		}
		return note("next", "run")
	case "executors":
		if a.sub == "setup" {
			return note("executors setup", "setup executor")
		}
		return ""
	}
	if repl, ok := deprecations[cmd]; ok {
		return note(cmd, repl)
	}
	return ""
}

func firstOf(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return ss[0]
}

// primaryToken is the command a row belongs to: its dispatch name, or for a
// documentation row the first word of its usage.
func primaryToken(c command) string {
	if len(c.names) > 0 {
		return c.names[0]
	}
	return firstOf(strings.Fields(c.usage))
}

// subKey is the first two words of a row's usage ("ui pair"), the key the
// sub-row policies use.
func subKey(c command) string {
	f := strings.Fields(c.usage)
	if len(f) > 2 {
		f = f[:2]
	}
	return strings.Join(f, " ")
}

// commands is the command table with the help policy applied. See the file
// comment.
func commands() []command {
	rows := baseCommands()
	for i := range rows {
		c := &rows[i]
		if !c.inHelp {
			continue
		}
		tok := primaryToken(*c)
		if exp, ok := experimentalToken[tok]; ok {
			c.experimental = exp
			continue
		}
		if !helpTokens[tok] || hiddenSubRow[subKey(*c)] {
			c.inHelp = false
			continue
		}
		if exp, ok := experimentalSubRow[subKey(*c)]; ok {
			c.experimental = exp
		}
	}
	return rows
}

// shownIn reports whether `idea help` lists the row for a project with the
// given experimental state.
func (c command) shownIn(st config.ExperimentalState) bool {
	return c.inHelp && (c.experimental == "" || st.Enabled(c.experimental))
}

// topLevelCount is the number of distinct top-level commands `idea help`
// lists for a state.
func topLevelCount(st config.ExperimentalState) int {
	seen := map[string]bool{}
	for _, c := range commands() {
		if c.shownIn(st) {
			seen[primaryToken(c)] = true
		}
	}
	return len(seen)
}

// cliExperimental is the experimental state of the project in the current
// directory. When a daemon is already running it asks the daemon, which also
// reads state a config cannot show (objectives, capture tokens, paired
// browsers); help never starts one. Without a daemon, or when the project is
// not registered, it falls back to the config alone. A directory with no
// readable config is the default: nothing on.
func cliExperimental() config.ExperimentalState {
	if st, ok := daemonExperimental(); ok {
		return st
	}
	cwd, err := os.Getwd()
	if err != nil {
		return config.NewExperimentalState(config.ExperimentalConfig{}, nil)
	}
	cfg, err := config.Load(filepath.Join(cwd, config.Dir))
	if err != nil {
		return config.NewExperimentalState(config.ExperimentalConfig{}, nil)
	}
	return config.NewExperimentalState(cfg.Harness.Experimental, cfg.Harness.InUse())
}

// daemonExperimental asks a running daemon for the project's experimental
// state (GET .../experimental). ok is false when there is no daemon, no
// registered project, or the daemon predates the endpoint.
func daemonExperimental() (config.ExperimentalState, bool) {
	if !healthy() {
		return config.ExperimentalState{}, false
	}
	c, err := newClient()
	if err != nil {
		return config.ExperimentalState{}, false
	}
	c.http = &http.Client{Timeout: 3 * time.Second}
	projectID, err := c.projectIDForCwd()
	if err != nil {
		return config.ExperimentalState{}, false
	}
	var view struct {
		Flags map[string]bool `json:"flags"`
		InUse []string        `json:"in_use"`
	}
	if err := c.do(http.MethodGet, "/api/v1/projects/"+url.PathEscape(projectID)+"/experimental", nil, &view); err != nil {
		return config.ExperimentalState{}, false
	}
	var flags config.ExperimentalConfig
	flags.Outcomes = view.Flags[config.ExpOutcomes]
	flags.Channels = view.Flags[config.ExpChannels]
	flags.Capture = view.Flags[config.ExpCapture]
	flags.Remote = view.Flags[config.ExpRemote]
	flags.Pairing = view.Flags[config.ExpPairing]
	flags.Automations = view.Flags[config.ExpAutomations]
	flags.OpenHands = view.Flags[config.ExpOpenHands]
	return config.NewExperimentalState(flags, view.InUse), true
}

// rowClass says how docs/cli.md files a row: current, experimental, a
// deprecated alias, or advanced (hidden, with no replacement).
func rowClass(c command) string {
	tok := primaryToken(c)
	if _, ok := experimentalToken[tok]; ok {
		return "experimental"
	}
	if _, ok := experimentalSubRow[subKey(c)]; ok {
		return "experimental"
	}
	if helpTokens[tok] && !hiddenSubRow[subKey(c)] {
		return "current"
	}
	if hiddenSubRow[subKey(c)] {
		return "alias"
	}
	if _, ok := deprecations[tok]; ok {
		return "alias"
	}
	return "advanced"
}

// ---------- the consolidated commands ----------

var gapsRiskFlags = func() flagSpec {
	f := flagSpec{"--risk": flagBool}
	for k, v := range gapsFlags {
		f[k] = v
	}
	return f
}()

func cmdStatusOrChanged(a cmdArgs, stdout, stderr io.Writer) error {
	if a.has("--changed") {
		return cmdChanged(a, stdout, stderr)
	}
	return cmdStatus(a, stdout, stderr)
}

func cmdInboxKind(a cmdArgs, stdout, stderr io.Writer) error {
	switch kind := a.value("--kind"); kind {
	case "":
		return cmdInbox(a, stdout, stderr)
	case "decisions":
		return cmdDecisions(a, stdout, stderr)
	case "questions":
		return cmdQuestions(a, stdout, stderr)
	case "reviews":
		return cmdReviews(a, stdout, stderr)
	case "triage":
		return cmdTriage(a, stdout, stderr)
	default:
		return usageErrorf("unknown --kind %q (use decisions, questions, reviews or triage)", kind)
	}
}

func cmdGapsOrRisk(a cmdArgs, stdout, stderr io.Writer) error {
	if a.has("--risk") {
		return cmdRisk(a, stdout, stderr)
	}
	return cmdGaps(a, stdout, stderr)
}

func cmdWatchAny(a cmdArgs, stdout, stderr io.Writer) error {
	events, log := a.value("--events"), a.has("--log")
	switch {
	case events != "" && log:
		return usageErrorf("--events and --log show different things; pick one")
	case log:
		return cmdLogs(a, stdout)
	case events != "":
		return cmdRunEvents(cmdArgs{
			sub:        "events",
			positional: append([]string{events}, a.positional...),
			flags:      a.flags,
		}, stdout, stderr)
	case a.has("--follow") || a.has("-f") || a.value("-n") != "":
		return usageErrorf("--follow and -n go with --events or --log")
	}
	return cmdWatchCommand(a, stdout, stderr)
}

func cmdUIOrOpen(a cmdArgs, stdout, stderr io.Writer) error {
	if a.sub != "" {
		return cmdUI(a, stdout, stderr)
	}
	if err := ensureDaemon(); err != nil {
		return withKind(kindDaemonUnavailable, err)
	}
	fmt.Fprintln(stdout, uiURL())
	return nil
}

// cmdSetup forwards to the command it groups: model, key, env, and the
// coding-agent wizard that was `executors setup`.
func cmdSetup(a cmdArgs, stdout, stderr io.Writer) error {
	var prefix []string
	switch a.sub {
	case "model":
		prefix = []string{"model"}
	case "key":
		prefix = []string{"key"}
	case "env":
		prefix = []string{"env"}
	case "executor":
		prefix = []string{"executors", "setup"}
	default:
		return usageErrorf("usage: idea setup <model|key|env|executor> …")
	}
	err := runQuiet(append(prefix, a.positional...), stdout, stderr)
	// The delegated command's parse hint names its own (deprecated) spelling,
	// `idea model --help`; point at the one the user typed.
	var ce *cliError
	if errors.As(err, &ce) && ce.kind == kindUsage && strings.HasPrefix(ce.hint, "`idea ") && strings.HasSuffix(ce.hint, " --help` shows its arguments and flags") {
		ce.hint = "`idea setup " + a.sub + " --help` shows its arguments and flags"
	}
	return err
}

func isChangeRef(s string) bool { return strings.HasPrefix(strings.ToUpper(s), "CHG-") }

// sans returns a with its first positional (the thing named) removed, which is
// what the PRD and plan handlers expect: only an optional initiative is left.
func sans(a cmdArgs) cmdArgs {
	a.positional = a.positional[min(1, len(a.positional)):]
	return a
}

// cmdApproveCmd is `idea approve <PRD|PLAN|CHG-n>`. A bare `approve`, or one
// whose argument names an initiative, is the old PRD approval.
func cmdApproveCmd(a cmdArgs, stdout, stderr io.Writer) error {
	if a.has("--apply") && a.has("--no-apply") {
		return usageErrorf("--apply and --no-apply contradict each other")
	}
	ref := a.arg(0)
	switch {
	case strings.EqualFold(ref, "PRD"):
		return cmdApprove(sans(a), stdout, stderr)
	case strings.EqualFold(ref, "PLAN"):
		return cmdApprovePlan(sans(a), stdout, stderr)
	case isChangeRef(ref):
		return approveChange(a, ref, stdout, stderr)
	case ref == "":
		return cmdApprove(a, stdout, stderr)
	}
	// `idea approve <initiative>` is the pre-consolidation spelling.
	return cmdApprove(a, stdout, stderr)
}

// approveChange approves a change set. Without autopilot it prints the command
// that applies it (`--apply` applies at once). Under autopilot the driver
// applies what is approved, so approving is all there is to do and a second
// apply here would race it; a change set the driver already applied, or is
// applying, is a success, not a conflict.
func approveChange(a cmdArgs, id string, stdout, stderr io.Writer) error {
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	var cs cliChangeSet
	if err := c.do("GET", changeSetResource(projectID, id, ""), nil, &cs); err != nil {
		return err
	}
	switch cs.Status {
	case "applied":
		fmt.Fprintln(stdout, ok("✓")+" "+id+muted(" is already applied"))
		return nil
	case "applying":
		fmt.Fprintln(stdout, ok("✓")+" "+id+muted(" is being applied"))
		return nil
	case "approved":
		fmt.Fprintln(stdout, muted(id+" is already approved"))
	default:
		if err := cmdReview(cmdArgs{positional: []string{id, "approve"}, flags: a.flags}, stdout, stderr); err != nil {
			return err
		}
	}
	if !a.has("--apply") {
		if !a.has("--no-apply") {
			if st, err := apStatusFor(c, projectID, cs.InitiativeID); err == nil && st.State != "off" {
				fmt.Fprintln(stdout, muted("autopilot applies it; ")+bold("idea watch")+muted(" follows the run"))
				return nil
			}
		}
		fmt.Fprintln(stdout, muted("next: ")+bold("idea approve "+id+" --apply")+muted("  (writes it to your workspace)"))
		return nil
	}
	return runChangeSetAction("apply", cmdArgs{positional: []string{id}, flags: a.flags}, stdout)
}

// cmdRejectCmd is `idea reject <PRD|PLAN|CHG-n>`.
func cmdRejectCmd(a cmdArgs, stdout, stderr io.Writer) error {
	ref := a.arg(0)
	switch {
	case strings.EqualFold(ref, "PRD"):
		if a.flags.bools["--changes"] {
			return usageErrorf("reject PRD regenerates from the review findings; --changes goes with a change set")
		}
		if a.has("--note") {
			// Until `has` counted value flags, --note here was dropped without
			// a word, and two park messages still suggest it. Say it is unused
			// rather than refuse the command those messages name.
			fmt.Fprintln(stderr, warn("note:")+" reject PRD regenerates from the review findings; the --note is not used")
		}
		return cmdRevise(sans(a), stdout, stderr)
	case strings.EqualFold(ref, "PLAN"):
		if a.has("--changes") {
			return usageErrorf("--changes goes with a change set; reject PLAN regenerates the plan (--note says what to change)")
		}
		return cmdRevisePlan(sans(a), stdout, stderr)
	case isChangeRef(ref):
		verdict := "reject"
		if a.has("--changes") {
			verdict = "changes_requested"
		}
		return cmdReview(cmdArgs{positional: []string{ref, verdict}, flags: a.flags}, stdout, stderr)
	}
	return usageErrorf("usage: idea reject <PRD|PLAN|CHG-n> [--note <text>] [--changes]")
}

// cmdShow is `idea show <prd|plan|tasks|explain|change|diff>`.
func cmdShow(a cmdArgs, stdout, stderr io.Writer) error {
	kind := strings.ToLower(a.arg(0))
	rest := a.positional[min(1, len(a.positional)):]
	export := a.has("--export")
	if kind == "" && export {
		kind = "prd" // `idea export` with no kind was the PRD
	}
	if kind == "" {
		return usageErrorf("usage: idea show <prd|plan|tasks|explain|change|diff> [--export] [--diff] [<initiative>]")
	}
	// --diff prints one change set's patch as text: not on a list, not on
	// another artifact, and not with --json (the JSON is the record; fetch the
	// diff text through `idea show change CHG-n --diff`).
	if a.has("--diff") && !((kind == "change" || kind == "changes") && len(rest) > 0 && isChangeRef(rest[0])) {
		return usageErrorf("--diff goes with one change set: `idea show change CHG-n --diff`")
	}
	if a.has("--diff") && a.has("--json") {
		return usageErrorf("--diff prints the patch as text and cannot be combined with --json")
	}
	rendered := func(what string) error {
		if a.has("--json") {
			return usageErrorf("--json is not supported for show %s (it is a markdown artifact); use `idea show tasks --json`", what)
		}
		return nil
	}
	switch kind {
	case "prd":
		if export {
			return cmdExport(cmdArgs{positional: append([]string{"prd"}, rest...)}, stdout, stderr)
		}
		if err := rendered("prd"); err != nil {
			return err
		}
		return cmdPRD(cmdArgs{positional: rest}, stdout, stderr)
	case "plan":
		if err := rendered("plan"); err != nil {
			return err
		}
		return cmdExport(cmdArgs{positional: append([]string{"execution_plan"}, rest...)}, stdout, stderr)
	case "tasks":
		if export {
			return usageErrorf("--export does not apply to tasks; use `idea show tasks --json`")
		}
		return cmdTasks(cmdArgs{positional: rest, flags: a.flags}, stdout, stderr)
	case "explain":
		return cmdExplain(cmdArgs{positional: rest, flags: a.flags}, stdout, stderr)
	case "diff":
		return cmdDiff(cmdArgs{positional: rest, flags: a.flags}, stdout, stderr)
	case "change", "changes":
		if export {
			return usageErrorf("--export does not apply to change sets; `idea show change CHG-n --diff` prints the code diff")
		}
		if len(rest) > 0 && isChangeRef(rest[0]) {
			return cmdChange(cmdArgs{positional: rest[:1], flags: a.flags}, stdout, stderr)
		}
		return cmdChanges(cmdArgs{positional: rest, flags: a.flags}, stdout, stderr)
	}
	if export {
		// Any other artifact kind: technical_design, verification_plan, …
		return cmdExport(cmdArgs{positional: append([]string{kind}, rest...)}, stdout, stderr)
	}
	return usageErrorf("unknown thing %q to show (use prd, plan, tasks, explain, change or diff; --export takes any artifact kind)", kind)
}

// cmdResolveCmd is `idea resolve <id> [<answer>]`: one verb for everything
// `idea inbox` lists. It looks at the id and the answer to decide whether the
// target is a decision, a question, a finding, an assumption or an inbox id.
func cmdResolveCmd(a cmdArgs, stdout, stderr io.Writer) error {
	if a.has("--accept-all") {
		if a.has("--reopen") || len(a.positional) > 1 {
			return usageErrorf("usage: idea resolve --accept-all [<initiative>]")
		}
		return cmdAcceptRecommendations(a, stdout, stderr)
	}
	ref := a.arg(0)
	if ref == "" {
		return usageErrorf(`usage: idea resolve <id> [<answer>] [--accept-all] [--reopen]  (idea inbox lists the ids)`)
	}
	if a.has("--reopen") {
		return cmdReopenDecision(a, stdout, stderr)
	}
	if strings.Contains(ref, ":") {
		return cmdResolveInbox(a, stdout, stderr)
	}
	second := a.arg(1)
	// A DEC- code is a decision whatever the answer says: "deferred", "rejected",
	// "accept" are valid resolution text and also dispositions and judgments.
	if strings.HasPrefix(strings.ToUpper(ref), "DEC-") {
		return cmdResolve(a, stdout, stderr)
	}
	// An opaque id: a decision first, then by what the answer looks like.
	err := cmdResolve(a, stdout, stderr)
	var ce *cliError
	if err == nil || !errors.As(err, &ce) || ce.kind != kindNotFound {
		return err
	}
	switch {
	case second == "accept" || second == "dispute" || second == "retract":
		return cmdAssumption(a, stdout, stderr)
	case contains(validDispositions, second):
		return cmdDisposition(a, stdout, stderr)
	}
	return cmdAnswer(a, stdout, stderr)
}
