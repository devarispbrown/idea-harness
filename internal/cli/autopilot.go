package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/git"
)

// The autopilot commands (milestone 10, S4): run, watch, inbox, resolve for an
// inbox item, release show|approve|discard, and the run report. Every one reads
// GET .../autopilot or GET .../inbox, so each also works with autopilot off,
// where the status is simply `off`.

// autopilotPollInterval is how often `idea run` and `idea watch` look at the
// status. A variable so a test does not wait.
var autopilotPollInterval = time.Second

// autopilotStallPolls is how many looks at a run that nobody is driving, and
// that is not moving, `idea run` makes before it asks what the initiative is
// waiting for instead.
const autopilotStallPolls = 5

type cliAPMerge struct {
	Merged        bool   `json:"merged"`
	SkippedReason string `json:"skipped_reason"`
	MergeSHA      string `json:"merge_sha"`
}

type cliAPTask struct {
	Code        string `json:"code"`
	Title       string `json:"title"`
	Wave        int    `json:"wave"`
	Status      string `json:"status"`
	Round       int    `json:"round"`
	MaxRounds   int    `json:"max_rounds"`
	LastFailure string `json:"last_failure"`
	ChangeSet   string `json:"change_set"`
	ParkReason  string `json:"park_reason"`
}

type cliAPCriterion struct {
	Key          string `json:"key"`
	Text         string `json:"text"`
	Status       string `json:"status"`
	Command      string `json:"command"`
	ExitCode     *int   `json:"exit_code"`
	ManualReason string `json:"manual_reason"`
	LastRun      *struct {
		ChangeSet string `json:"change_set"`
		Passed    bool   `json:"passed"`
		ExitCode  int    `json:"exit_code"`
		Line      string `json:"line"`
	} `json:"last_run"`
}

type cliAPRequirement struct {
	Code     string           `json:"code"`
	Title    string           `json:"title"`
	Status   string           `json:"status"`
	Criteria []cliAPCriterion `json:"criteria"`
}

type cliAPReport struct {
	Rounds        int `json:"rounds"`
	RoundsPerTask map[string]int
	Parked        []struct {
		Task   string `json:"task"`
		Reason string `json:"reason"`
		Why    string `json:"why"`
	} `json:"parked"`
	AgentMinutes           float64 `json:"agent_minutes"`
	SpendUSD               float64 `json:"spend_usd"`
	AgentSpendMeasured     bool    `json:"agent_spend_measured"`
	UnmeasuredAgentMinutes float64 `json:"unmeasured_agent_minutes"`
	Commits                []struct {
		Task      string `json:"task"`
		ChangeSet string `json:"change_set"`
		SHA       string `json:"sha"`
	} `json:"commits"`
	Satisfied []struct {
		Task string `json:"task"`
		Why  string `json:"why"`
	} `json:"satisfied"`
	Decided []struct {
		Kind   string `json:"kind"`
		Item   string `json:"item"`
		Chosen string `json:"chosen"`
	} `json:"decided"`
	MaxRounds    int                `json:"max_rounds"`
	MaxMinutes   int                `json:"max_minutes"`
	Branch       string             `json:"branch"`
	StartBranch  string             `json:"start_branch"`
	Requirements []cliAPRequirement `json:"requirements"`
	Hotspots     struct {
		Suppression    []string `json:"suppression"`
		Tamper         []string `json:"tamper"`
		ProtectedPaths []string `json:"protected_paths"`
		WeakVerify     []string `json:"weak_verify"`
		TestCountDelta *int     `json:"test_count_delta"`
	} `json:"hotspots"`
	Merge           *cliAPMerge `json:"merge"`
	Warnings        []string    `json:"warnings"`
	InboxCount      int         `json:"inbox_count"`
	Demo            bool        `json:"demo"`
	CommitsUnsigned bool        `json:"commits_unsigned"`
	Summary         string      `json:"summary"`
}

type cliAPStatus struct {
	Enabled       bool        `json:"enabled"`
	Driven        bool        `json:"driven"`
	State         string      `json:"state"`
	Why           string      `json:"why"`
	DriverRunning bool        `json:"driver_running"`
	Branch        string      `json:"branch"`
	StartBranch   string      `json:"start_branch"`
	Merge         *cliAPMerge `json:"merge"`
	Tasks         []cliAPTask `json:"tasks"`
	Report        cliAPReport `json:"report"`
}

type cliInboxAction struct {
	Label  string         `json:"label"`
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body"`
}

type cliInboxItem struct {
	ID           string           `json:"id"`
	Kind         string           `json:"kind"`
	InitiativeID string           `json:"initiative_id"`
	Title        string           `json:"title"`
	Detail       string           `json:"detail"`
	Reason       string           `json:"reason"`
	CreatedAt    string           `json:"created_at"`
	Actions      []cliInboxAction `json:"actions"`
}

func apStatusFor(c *client, projectID, iniID string) (cliAPStatus, error) {
	var st cliAPStatus
	err := c.do("GET", initiativeResource(projectID, iniID, "autopilot"), nil, &st)
	return st, err
}

// apTerminal reports whether a run has ended: nothing more happens without a person.
func apTerminal(st cliAPStatus) bool {
	switch st.State {
	case "merged", "failed", "off":
		return true
	case "complete", "parked":
		// `complete` is reached before the driver merges the release, so the
		// run has not ended until the driver has.
		return !st.DriverRunning
	}
	return false
}

// Enabling -----------------------------------------------------------------------

// enableAutopilotForProject is what `idea new --autopilot` does in a project
// that has autopilot off: it writes `autopilot.enabled: true` and the default
// caps to harness.yaml and says so in one line. It reports whether it wrote.
func enableAutopilotForProject(cwd string, stdout io.Writer) (bool, error) {
	dir := filepath.Join(cwd, config.Dir)
	cfg, err := config.Load(dir)
	if err != nil {
		return false, err
	}
	a := cfg.Harness.Autopilot
	if a.Enabled {
		return false, nil
	}
	if !git.IsRepository(cwd) || !git.HasCommits(context.Background(), cwd) {
		return false, usageErrorf("autopilot works in a git worktree, and this folder is not a git repository with a commit; " +
			"run `git init` and make a first commit, then try again")
	}
	// Only the autopilot block (and the default dollar cap, when none is set)
	// is written; the rest of the file, comments included, is left alone.
	if err := patchAutopilotYAML(filepath.Join(dir, "harness.yaml")); err != nil {
		return false, err
	}
	if a.MaxRoundsPerTask == 0 {
		a.MaxRoundsPerTask = config.DefaultMaxRoundsPerTask
	}
	if a.MaxReleaseMinutes == 0 {
		a.MaxReleaseMinutes = config.DefaultMaxReleaseMinutes
	}
	fmt.Fprintf(stdout, "%s %s\n", ok("✓ autopilot turned on for this project:"),
		muted(fmt.Sprintf("wrote autopilot.enabled: true to %s/harness.yaml (%d rounds per task, %d agent minutes; edit it to change them)",
			config.Dir, a.RoundsPerTask(), a.ReleaseMinutes())))
	return true, nil
}

// Following a run ------------------------------------------------------------------

func apTaskRow(t cliAPTask) string {
	title := t.Title
	if r := []rune(title); len(r) > 28 {
		title = string(r[:27]) + "…"
	}
	var s string
	switch t.Status {
	case "applied":
		s = ok("✓ applied") + "  " + t.ChangeSet
		if t.Round > 1 {
			s += fmt.Sprintf("  %d fix round(s)", t.Round-1)
		}
	case "running":
		s = accent("● running") + fmt.Sprintf("  round %d/%d", t.Round, t.MaxRounds)
		if t.LastFailure != "" {
			s += muted("  (last: " + t.LastFailure + ")")
		}
	case "parked":
		s = warn("✗ parked") + "  " + t.ParkReason
		if t.LastFailure != "" {
			s += muted("  (" + t.LastFailure + ")")
		}
	case "cancelled":
		s = muted("– cancelled")
	default:
		s = muted("○ waiting")
		if t.Round > 0 {
			s += muted(fmt.Sprintf("  round %d/%d", t.Round, t.MaxRounds))
			if t.LastFailure != "" {
				s += muted("  (last: " + t.LastFailure + ")")
			}
		}
	}
	return fmt.Sprintf("%-7s %-28s %s", t.Code, title, s)
}

// followAutopilot prints the task table, then a line for each change, until the
// run ends. It returns the last status.
func followAutopilot(c *client, projectID, iniID string, st cliAPStatus, jsonOut bool, stdout io.Writer) (cliAPStatus, error) {
	rows := map[string]string{}
	lastState := ""
	stalled := 0
	first := true
	for {
		if jsonOut {
			b, _ := json.Marshal(st)
			if first || string(b) != lastState {
				fmt.Fprintln(stdout, string(b))
				lastState = string(b)
			}
		} else {
			if first {
				if st.Branch != "" {
					fmt.Fprintln(stdout, muted("branch "+st.Branch+orEmptyStr(" (from ", st.StartBranch, ")")))
				}
			}
			for _, t := range st.Tasks {
				if row := apTaskRow(t); rows[t.Code] != row {
					rows[t.Code] = row
					fmt.Fprintln(stdout, row)
				}
			}
			if line := st.State + ": " + termSafe(st.Why); line != lastState && (!first || st.State != "waiting") {
				lastState = line
				fmt.Fprintln(stdout, muted(line))
			}
		}
		first = false
		if apTerminal(st) {
			return st, nil
		}
		if st.State == "waiting" && !st.DriverRunning {
			stalled++
			if stalled == 2 {
				// Nobody is driving: start a driver (resume is idempotent).
				_ = c.do("POST", initiativeResource(projectID, iniID, "autopilot/resume"), map[string]any{"start_driver_only": true}, nil)
			}
			if stalled >= autopilotStallPolls {
				return st, errStalled
			}
		} else {
			stalled = 0
		}
		time.Sleep(autopilotPollInterval)
		var err error
		if st, err = apStatusFor(c, projectID, iniID); err != nil {
			return st, err
		}
	}
}

// errStalled says the run is waiting on something no driver will do.
var errStalled = fmt.Errorf("the run is waiting and no autopilot driver is working on it")

func orEmptyStr(pre, s, post string) string {
	if s == "" {
		return ""
	}
	return pre + s + post
}

// attachAutopilot follows an autopilot run to its end (starting a driver if
// none is running), prints the run report and returns the exit status: nil for
// a finished run, a gate error for a parked one, a run-failed error for a failed one.
func attachAutopilot(c *client, projectID, iniID string, stdout, stderr io.Writer) error {
	st, err := apStatusFor(c, projectID, iniID)
	if err != nil {
		return err
	}
	if st.State == "off" {
		return errorf(kindConflict, "autopilot is off for this project; `idea run --until-done` is the manual loop, or run `idea new \"<idea>\" --autopilot`")
	}
	if !apTerminal(st) && !st.DriverRunning && (st.State == "waiting" || st.State == "paused") {
		_ = c.do("POST", initiativeResource(projectID, iniID, "autopilot/resume"), map[string]any{"start_driver_only": true}, nil)
	}
	if !apTerminal(st) {
		fmt.Fprintln(stdout, muted("autopilot is running; Ctrl-C only stops watching (idea cancel stops the run)"))
	}
	st, err = followAutopilot(c, projectID, iniID, st, false, stdout)
	if err == errStalled {
		step, nerr := nextAction(c, projectID, iniID)
		if nerr != nil {
			return nerr
		}
		fmt.Fprintln(stdout, muted(termSafe(st.Why)))
		if err := renderNextAction(step, stdout); err != nil {
			return err
		}
		return reviewGateError(step)
	}
	if err != nil {
		return err
	}
	return finishRun(c, projectID, iniID, st, stdout)
}

// finishRun prints the report for an ended run and turns its outcome into an exit status.
func finishRun(c *client, projectID, iniID string, st cliAPStatus, stdout io.Writer) error {
	switch st.State {
	case "failed":
		fmt.Fprintln(stdout)
		failure := st.Why
		return failedInitiativeError(failure)
	case "parked":
		fmt.Fprintln(stdout)
		printRunReport(st, stdout)
		return &cliError{kind: kindGateUnmet, err: fmt.Errorf("autopilot stopped: %s", st.Why),
			hint: "`idea inbox` lists what needs you; `idea resolve <id>` clears it and the run carries on"}
	}
	fmt.Fprintln(stdout)
	printRunReport(st, stdout)
	if st.State == "complete" && st.Merge != nil && !st.Merge.Merged {
		// The work is done and committed, but it is not in your branch.
		return &cliError{kind: kindGateUnmet, err: fmt.Errorf("the run completed but the merge was skipped: %s", st.Merge.SkippedReason),
			hint: "`idea release approve` merges it once the cause is gone, or `idea release approve --pr` opens a pull request"}
	}
	return nil
}

// The run report ---------------------------------------------------------------------

func apCriterionNumber(key string) string {
	if i := strings.LastIndex(key, ":"); i >= 0 {
		if n, err := strconv.Atoi(key[i+1:]); err == nil {
			return "AC-" + strconv.Itoa(n+1)
		}
	}
	return "AC"
}

func printRunReport(st cliAPStatus, w io.Writer) {
	r := st.Report
	title := "Run report"
	fmt.Fprintln(w, heading(title))
	if r.Demo {
		fmt.Fprintln(w, warn("DEMO")+muted(" — the demo provider wrote this; the output is synthetic. Configure a model with `idea setup model set <provider/model>`."))
	}
	fmt.Fprintln(w, muted("state    ")+st.State+muted(" — "+termSafe(st.Why)))

	fmt.Fprintln(w, bold("\nRequirements"))
	if len(r.Requirements) == 0 {
		fmt.Fprintln(w, muted("  none"))
	}
	for _, rq := range r.Requirements {
		mark := muted("· pending")
		switch rq.Status {
		case "verified":
			mark = ok("✓ verified")
		case "failed":
			mark = errText("✗ failed")
		case "needs_you":
			mark = warn("◐ needs you")
		}
		fmt.Fprintf(w, "  %-7s %s  %s\n", rq.Code, mark, muted(rq.Title))
		for _, cr := range rq.Criteria {
			fmt.Fprintf(w, "      %s %s\n", apCriterionNumber(cr.Key), criterionLine(cr))
		}
	}

	fmt.Fprintln(w, bold("\nCommits")+muted("  (harness commits are unsigned: commit.gpgsign=false)"))
	if len(r.Commits) == 0 {
		fmt.Fprintln(w, muted("  none"))
	}
	for _, cm := range r.Commits {
		sha := cm.SHA
		if len(sha) > 8 {
			sha = sha[:8]
		}
		fmt.Fprintf(w, "  %s  %s (%s)\n", code(sha), cm.Task, cm.ChangeSet)
	}

	fmt.Fprintln(w, bold("\nParked"))
	if len(r.Parked) == 0 {
		fmt.Fprintln(w, muted("  nothing"))
	}
	for _, p := range r.Parked {
		fmt.Fprintf(w, "  %s %s: %s\n", warn(p.Task), p.Reason, termSafe(p.Why))
	}

	if len(r.Warnings) > 0 {
		fmt.Fprintln(w, bold("\nWarnings"))
		for _, wn := range r.Warnings {
			fmt.Fprintf(w, "  %s %s\n", warn("!"), termSafe(wn))
		}
	}

	if len(r.Satisfied) > 0 {
		fmt.Fprintln(w, bold("\nSatisfied, nothing to change"))
		for _, s := range r.Satisfied {
			fmt.Fprintf(w, "  %s %s\n", s.Task, muted(termSafe(s.Why)))
		}
	}

	if len(r.Decided) > 0 {
		fmt.Fprintln(w, bold("\nDecided by autopilot")+muted("  (audit these)"))
		for _, d := range r.Decided {
			fmt.Fprintf(w, "  %s %s %s %s\n", muted(d.Kind), d.Item, muted("->"), d.Chosen)
		}
	}

	fmt.Fprintln(w, bold("\nHotspots")+muted("  (read these first)"))
	h := r.Hotspots
	listOrNone := func(label string, items []string) {
		if len(items) == 0 {
			fmt.Fprintf(w, "  %-16s %s\n", label, muted("none open"))
			return
		}
		for i, it := range items {
			l := ""
			if i == 0 {
				l = label
			}
			fmt.Fprintf(w, "  %-16s %s\n", l, warn(it))
		}
	}
	listOrNone("suppression", h.Suppression)
	listOrNone("verify tamper", h.Tamper)
	listOrNone("protected paths", h.ProtectedPaths)
	listOrNone("weak verify", h.WeakVerify)
	if h.TestCountDelta != nil {
		fmt.Fprintf(w, "  %-16s %+d\n", "test count", *h.TestCountDelta)
	} else {
		fmt.Fprintf(w, "  %-16s %s\n", "test count", muted("not measured"))
	}

	fmt.Fprintln(w, bold("\nSpend"))
	spend := fmt.Sprintf("$%.2f measured", r.SpendUSD)
	if r.UnmeasuredAgentMinutes > 0 {
		spend += fmt.Sprintf(", %.1f agent minutes unmeasured (the agent reported no cost)", r.UnmeasuredAgentMinutes)
	} else {
		spend += fmt.Sprintf(", %.1f agent minutes", r.AgentMinutes)
	}
	fmt.Fprintf(w, "  %s\n  %s\n", spend,
		muted(fmt.Sprintf("%d of %d rounds, %.0f of %d minutes", r.Rounds, r.MaxRounds, r.AgentMinutes, r.MaxMinutes)))

	fmt.Fprintln(w, bold("\nMerge"))
	switch {
	case st.Merge != nil && st.Merge.Merged:
		fmt.Fprintln(w, "  "+ok("✓ merged")+" "+st.Branch+orEmptyStr(" into ", st.StartBranch, "")+muted(orEmptyStr(" (", st.Merge.MergeSHA, ")")))
	case st.Merge != nil:
		fmt.Fprintln(w, "  "+warn("not merged")+": "+st.Merge.SkippedReason)
		fmt.Fprintln(w, muted("  the commits are on "+st.Branch))
	case st.Branch != "":
		fmt.Fprintln(w, muted("  "+st.Branch+" has not been merged"))
	default:
		fmt.Fprintln(w, muted("  no release branch"))
	}

	fmt.Fprintln(w)
	switch {
	case r.InboxCount > 0:
		fmt.Fprintf(w, "%s %s\n", warn(fmt.Sprintf("%d item(s) need you", r.InboxCount)), muted("— idea inbox"))
	case st.State == "parked":
		// Real run 12: a run parked on the verification gate has no inbox item,
		// and this printed "nothing needs you" under a park that needed one.
		fmt.Fprintln(w, warn("the run is parked and needs you")+": "+termSafe(st.Why))
	default:
		fmt.Fprintln(w, ok("✓ nothing needs you"))
	}
	if st.Merge != nil && !st.Merge.Merged && st.Branch != "" {
		fmt.Fprintln(w, muted("next: ")+bold("idea release approve")+muted("  (merge, or --pr for a pull request)"))
	}
	if r.Demo {
		fmt.Fprintln(w, warn("DEMO")+muted(" — synthetic output"))
	}
}

func criterionLine(cr cliAPCriterion) string {
	cmd := termSafe(cr.Command)
	switch cr.Status {
	case "pass":
		return ok("✓") + " " + cmdWithExit(cmd, cr.ExitCode, "passed")
	case "fail":
		return errText("✗") + " " + cmdWithExit(cmd, cr.ExitCode, "failed")
	case "waived":
		return muted("– waived")
	case "needs_you":
		s := warn("◐") + " manual: " + cr.Text
		if cr.ManualReason != "" {
			s += muted(" (" + cr.ManualReason + ")")
		}
		return s
	}
	if cmd != "" {
		if lr := cr.LastRun; lr != nil {
			// It ran on a change set that was not applied (the task parked,
			// or a later round is pending): say how it went there.
			if lr.Passed {
				return ok("✓") + " " + cmd + muted(fmt.Sprintf(" (exit 0 on %s, not applied)", lr.ChangeSet))
			}
			s := errText("✗") + " " + cmd + muted(fmt.Sprintf(" (exit %d on %s)", lr.ExitCode, lr.ChangeSet))
			if lr.Line != "" {
				s += "\n        " + errText(termSafe(lr.Line))
			}
			return s
		}
		return muted("· " + cmd + " (not run)")
	}
	return muted("· not verified: " + cr.Text)
}

func cmdWithExit(cmd string, exit *int, fallback string) string {
	if cmd == "" {
		return fallback
	}
	if exit != nil {
		return fmt.Sprintf("%s (exit %d)", cmd, *exit)
	}
	return cmd
}

// Commands ---------------------------------------------------------------------------

// cmdRunCommand is `idea run [--until-done] [--note <text>]`; `run events …` is cmdRun's old job.
func cmdRunCommand(a cmdArgs, stdout, stderr io.Writer) error {
	if a.sub == "events" {
		return cmdRunEvents(a, stdout, stderr)
	}
	if !a.has("--retry") {
		if a.value("--model") != "" {
			return usageErrorf("--model goes with --retry: idea run --retry [--model <provider/model>] [--note <text>]")
		}
		if len(a.positional) > 0 {
			return usageErrorf("usage: idea run [--until-done] [--note <text>] | idea run --retry [--model <provider/model>] [--note <text>] | idea watch --events <run-id|current> [<initiative>] [--follow] [--json]")
		}
	}
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, a.positional)
	if err != nil {
		return err
	}
	st, err := apStatusFor(c, projectID, iniID)
	if err != nil {
		return err
	}
	if a.has("--retry") {
		// Once, on request: the retry `idea retry` does, with its --model and
		// --note. A plain `run` on a failed initiative stops and names this
		// flag. Under autopilot the driver is restarted after it, since a retry
		// starts the pipeline over from the failed phase.
		if err := cmdRetry(cmdArgs{positional: a.positional, flags: a.flags}, stdout, stderr); err != nil {
			return err
		}
		if st.State != "off" {
			return attachAutopilot(c, projectID, iniID, stdout, stderr)
		}
		return nil
	}
	if a.value("--note") != "" && st.State != "off" {
		return usageErrorf("--note steers the next task `idea run` starts, and under autopilot the driver starts them: use `idea steer current \"<note>\"` on a live run, or `idea run --retry --note` after a failure")
	}
	if st.State == "off" {
		// Autopilot off: the same loop `idea next` has, stopping at a person.
		// --note rides the first task it starts, so it is refused up front
		// when nothing the loop can do next starts one.
		note := a.value("--note")
		if note != "" {
			step, err := nextAction(c, projectID, iniID)
			if err != nil {
				return err
			}
			if err := checkRunNote(step.Action, a.has("--until-done")); err != nil {
				return err
			}
		}
		noteUsed := false
		if err := nextLoop(c, projectID, iniID, a.has("--until-done"), note, &noteUsed, true, stdout, stderr); err != nil {
			return err
		}
		if note != "" && !noteUsed {
			fmt.Fprintln(stderr, warn("the --note was not used:")+" the loop stopped for you before it started a task; run `idea run --note \"<text>\"` again once it reaches one")
		}
		if step, err := nextAction(c, projectID, iniID); err == nil && (step.Action == "done" || step.Action == "release") {
			if st, err = apStatusFor(c, projectID, iniID); err == nil {
				fmt.Fprintln(stdout)
				printRunReport(st, stdout)
			}
		}
		return nil
	}
	return attachAutopilot(c, projectID, iniID, stdout, stderr)
}

// cmdWatchCommand is `idea watch [<initiative>] [--json]`.
func cmdWatchCommand(a cmdArgs, stdout, stderr io.Writer) error {
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, a.positional)
	if err != nil {
		return err
	}
	st, err := apStatusFor(c, projectID, iniID)
	if err != nil {
		return err
	}
	if st.State == "off" && !a.has("--json") {
		// Autopilot off: the original spinner that follows the PRD run.
		return watchInitiative(c, projectID, iniID, stdout)
	}
	if st.State == "off" {
		// The daemon also answers "off" for an initiative autopilot already
		// ran (journal, branch, tasks, report present), so the object stays
		// whole. Only when there is nothing to report is the why made clear
		// that no autopilot run exists to stream.
		if !st.Driven && st.Branch == "" && len(st.Tasks) == 0 {
			st.Why = "autopilot is off for this project, so there is no autopilot run to stream; `idea status --json` reports a manual run"
		}
		b, _ := json.Marshal(st)
		fmt.Fprintln(stdout, string(b))
		return nil
	}
	if _, err := followAutopilot(c, projectID, iniID, st, a.has("--json"), stdout); err != nil && err != errStalled {
		return err
	}
	return nil
}

func inboxFor(c *client, projectID, iniID string) ([]cliInboxItem, error) {
	path := "/api/v1/projects/" + url.PathEscape(projectID) + "/inbox"
	if iniID != "" {
		path += "?initiative=" + url.QueryEscape(iniID)
	}
	var out struct {
		Items []cliInboxItem `json:"items"`
	}
	if err := c.do("GET", path, nil, &out); err != nil {
		return nil, err
	}
	sortInboxItems(out.Items)
	return out.Items, nil
}

// inboxKindOrder is the web UI's order (web/src/inbox.ts KIND_ORDER): what
// blocks the most work leads, and a gate's approval holds the whole run.
// `idea inbox` used to list in the server's order, approval last.
var inboxKindOrder = []string{"approval", "release", "parked_task", "change_set", "finding", "decision", "question", "manual_criterion"}

// sortInboxItems orders by kind, then oldest first, keeping the server's order
// for ties; unknown kinds sort last. It never drops an item.
func sortInboxItems(items []cliInboxItem) {
	rank := func(kind string) int {
		for i, k := range inboxKindOrder {
			if k == kind {
				return i
			}
		}
		return len(inboxKindOrder)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if ri, rj := rank(items[i].Kind), rank(items[j].Kind); ri != rj {
			return ri < rj
		}
		ti, _ := time.Parse(time.RFC3339Nano, items[i].CreatedAt)
		tj, _ := time.Parse(time.RFC3339Nano, items[j].CreatedAt)
		return ti.Before(tj)
	})
}

// cmdInbox is `idea inbox [<initiative>] [--json]`.
func cmdInbox(a cmdArgs, stdout, _ io.Writer) error {
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID := ""
	if len(a.positional) > 0 {
		if iniID, err = resolveInitiative(c, projectID, a.positional); err != nil {
			return err
		}
	}
	items, err := inboxFor(c, projectID, iniID)
	if err != nil {
		return err
	}
	if a.has("--json") {
		if items == nil {
			items = []cliInboxItem{}
		}
		b, _ := json.MarshalIndent(map[string]any{"items": items}, "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, ok("✓ the inbox is empty")+muted(" — nothing needs you"))
		return nil
	}
	fmt.Fprintf(stdout, "%s\n", heading(fmt.Sprintf("%d item(s) need you", len(items))))
	for _, it := range items {
		fmt.Fprintf(stdout, "  %s  %s\n", code(shortID(it)), termSafe(it.Title))
		if hint := resolveHint(it); hint != "" {
			fmt.Fprintf(stdout, "      %s\n", muted(hint))
		} else if it.Detail != "" {
			// Nothing to run from here: say why, or the line reads as a
			// command that went missing (real run 18: an approval held until
			// the [NEEDS CLARIFICATION] questions are answered).
			fmt.Fprintf(stdout, "      %s\n", muted(termSafe(it.Detail)))
		}
	}
	return nil
}

// shortID is an item's id without its initiative prefix (`decision:DEC-1`),
// which `idea resolve` accepts when it is unambiguous.
func shortID(it cliInboxItem) string {
	return strings.TrimPrefix(it.ID, it.InitiativeID+":")
}

func hasPlaceholder(a cliInboxAction) bool {
	for _, v := range a.Body {
		if s, ok := v.(string); ok && strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
			return true
		}
	}
	return false
}

// resolveHint is the command that resolves an item.
func resolveHint(it cliInboxItem) string {
	if len(it.Actions) == 0 {
		return ""
	}
	if len(it.Actions) == 1 && !hasPlaceholder(it.Actions[0]) {
		return "idea resolve " + shortID(it) + "  — " + it.Actions[0].Label
	}
	if hasPlaceholder(it.Actions[len(it.Actions)-1]) {
		return `idea resolve ` + shortID(it) + ` "<answer>"`
	}
	var labels []string
	for i, a := range it.Actions {
		labels = append(labels, fmt.Sprintf("%d %s", i+1, a.Label))
	}
	return "idea resolve " + shortID(it) + " <" + strings.Join(labels, " | ") + ">"
}

// pickAction chooses which of an item's actions an `idea resolve` performs, and
// fills in the answer where an action waits for one.
func pickAction(it cliInboxItem, answer string) (cliInboxAction, map[string]any, error) {
	choices := resolveHint(it)
	var act *cliInboxAction
	for i := range it.Actions {
		if hasPlaceholder(it.Actions[i]) {
			if answer == "" {
				return cliInboxAction{}, nil, usageErrorf("%s needs an answer: %s", shortID(it), choices)
			}
			act = &it.Actions[i]
		}
	}
	if act == nil {
		switch {
		case len(it.Actions) == 0:
			return cliInboxAction{}, nil, errorf(kindConflict, "%s has nothing to resolve from here", shortID(it))
		case answer != "":
			if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(it.Actions) {
				act = &it.Actions[n-1]
			}
			// Exact first (a label, or a body value such as "approved"); a
			// substring only when it picks out one choice. A substring match
			// on the first label let `req` select "Mark all criteria of REQ-1
			// verified" (UX pass 2026-12).
			for i := range it.Actions {
				if act == nil && strings.EqualFold(it.Actions[i].Label, answer) {
					act = &it.Actions[i]
				}
			}
			// A body value ("approved") picks an action only when no other
			// action carries it: both criterion actions carry the
			// requirement, and `REQ-1` picked "verified" (red-team review).
			if act == nil {
				var hits []int
				for i := range it.Actions {
					for _, v := range it.Actions[i].Body {
						if s, ok := v.(string); ok && strings.EqualFold(s, answer) {
							hits = append(hits, i)
							break
						}
					}
				}
				if len(hits) == 1 {
					act = &it.Actions[hits[0]]
				}
			}
			if act == nil {
				var hits []int
				for i := range it.Actions {
					if strings.Contains(strings.ToLower(it.Actions[i].Label), strings.ToLower(answer)) {
						hits = append(hits, i)
					}
				}
				if len(hits) == 1 {
					act = &it.Actions[hits[0]]
				}
			}
			if act == nil {
				return cliInboxAction{}, nil, usageErrorf("%q is not one of the choices for %s: %s", answer, shortID(it), choices)
			}
		case len(it.Actions) == 1:
			act = &it.Actions[0]
		default:
			for i := range it.Actions {
				if strings.Contains(it.Actions[i].Label, "(recommended)") && act == nil {
					act = &it.Actions[i]
				}
			}
			// No default for a criterion or a release: "verified" and "merge"
			// are judgments, and a bare `idea resolve manual:REQ-1#0` used to
			// make the first one silently.
			if act == nil {
				return cliInboxAction{}, nil, usageErrorf("%s has several ways to resolve it: %s", shortID(it), choices)
			}
		}
	}
	var body map[string]any
	if act.Body != nil {
		body = map[string]any{}
		for k, v := range act.Body {
			if s, ok := v.(string); ok && strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
				v = answer
			}
			body[k] = v
		}
	}
	return *act, body, nil
}

// cmdResolveAny is `idea resolve`: an inbox id (decision:DEC-1, parked:TASK-2,
// manual:REQ-1#0 ...) resolves that inbox item; anything else is the original
// decision form, `resolve <decision> <option#>|"<resolution>"`.
func cmdResolveAny(a cmdArgs, stdout, stderr io.Writer) error {
	if strings.Contains(a.arg(0), ":") {
		return cmdResolveInbox(a, stdout, stderr)
	}
	return cmdResolve(a, stdout, stderr)
}

// cmdResolveInbox is `idea resolve <inbox-id> [<answer>] [<initiative>]`.
func cmdResolveInbox(a cmdArgs, stdout, _ io.Writer) error {
	id := a.arg(0)
	answer := a.arg(1)
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, a.positional[min(2, len(a.positional)):])
	if err != nil {
		return err
	}
	items, err := inboxFor(c, projectID, "")
	if err != nil {
		return err
	}
	var match []cliInboxItem
	for _, it := range items {
		if (strings.EqualFold(it.ID, id) || strings.EqualFold(it.ID, it.InitiativeID+":"+id)) && it.InitiativeID == iniID {
			match = []cliInboxItem{it}
			break
		}
	}
	if len(match) == 0 {
		for _, it := range items {
			if strings.EqualFold(it.ID, id) || strings.EqualFold(it.ID, it.InitiativeID+":"+id) {
				match = append(match, it)
			}
		}
	}
	switch len(match) {
	case 0:
		return errorf(kindNotFound, "nothing in the inbox is called %q; `idea inbox` lists what is there", id)
	case 1:
	default:
		return usageErrorf("%q is in more than one initiative's inbox; name the initiative: idea resolve %s <answer> <initiative>", id, id)
	}
	it := match[0]
	act, body, err := pickAction(it, answer)
	if err != nil {
		return err
	}
	var out map[string]any
	if body == nil {
		err = c.do(act.Method, act.Path, nil, &out)
	} else {
		err = c.do(act.Method, act.Path, body, &out)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, ok("✓ resolved")+" "+code(it.ID)+muted(" — "+act.Label))
	switch {
	case strings.HasSuffix(act.Path, "/release/approve"):
		return printApproval(out, it.InitiativeID, stdout)
	case strings.HasSuffix(act.Path, "/autopilot/resume"), it.Kind == "approval":
		fmt.Fprintln(stdout, muted("autopilot carries on by itself: ")+bold("idea watch")+muted(" follows it"))
	case it.Kind == "decision" || it.Kind == "question" || it.Kind == "finding":
		printNextAfterJudgment(c, projectID, it.InitiativeID, stdout)
	}
	return nil
}

// release ----------------------------------------------------------------------------

func printApproval(out map[string]any, _ string, stdout io.Writer) error {
	str := func(k string) string { s, _ := out[k].(string); return s }
	switch {
	case str("pr_url") != "":
		fmt.Fprintln(stdout, ok("✓ pull request opened:")+" "+str("pr_url"))
		fmt.Fprintln(stdout, muted("the branch is not merged here; merge the pull request on your host"))
	case out["merged"] == true:
		msg := "✓ merged into your branch"
		if sha := str("merge_sha"); sha != "" {
			msg += " (" + sha[:min(8, len(sha))] + ")"
		}
		fmt.Fprintln(stdout, ok(msg))
		fmt.Fprintln(stdout, muted("the idea/<slug> branch is kept; `idea release discard` removes it"))
	default:
		fmt.Fprintln(stdout, warn("not merged: ")+str("skipped_reason"))
		return &cliError{kind: kindConflict, err: fmt.Errorf("the release was not merged: %s", str("skipped_reason")),
			hint: "fix that and run `idea release approve` again, or `idea release approve --pr` to open a pull request instead"}
	}
	return nil
}

// cmdRelease is `idea release show|approve|discard`.
func cmdRelease(a cmdArgs, stdout, _ io.Writer) error {
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, a.positional)
	if err != nil {
		return err
	}
	switch a.sub {
	case "show":
		st, err := apStatusFor(c, projectID, iniID)
		if err != nil {
			return err
		}
		if a.has("--json") {
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		printRunReport(st, stdout)
		return nil
	case "approve":
		var out map[string]any
		body := map[string]any{"pr": a.has("--pr")}
		if err := c.do("POST", initiativeResource(projectID, iniID, "release/approve"), body, &out); err != nil {
			return err
		}
		return printApproval(out, iniID, stdout)
	case "discard":
		if err := c.do("POST", initiativeResource(projectID, iniID, "release/discard"), nil, nil); err != nil {
			return err
		}
		fmt.Fprintln(stdout, ok("✓ discarded")+muted(" the release worktree and its branch (merged work stays in your branch)"))
		return nil
	}
	return usageErrorf("usage: idea release show|approve [--pr]|discard [<initiative>]")
}

// checkRunNote refuses `idea run --note` when the note could not reach a task:
// the next step is not one that leads to an execute. Without --until-done the
// single step has to be the execute itself; with it, advance and verify steps
// run first, but a step that waits for a person ends the loop with the note
// unused.
func checkRunNote(action string, untilDone bool) error {
	switch {
	case action == "execute":
		return nil
	case untilDone && (action == "advance" || action == "verify" || action == "start"):
		return nil
	case untilDone:
		return usageErrorf("--note steers the next task `idea run` starts, and the next step is %q, which waits for you before any task: do that step, then run `idea run --until-done --note \"<text>\"`", action)
	default:
		return usageErrorf("--note steers the next task `idea run` starts, and the next step is %q, not a task: add --until-done to go on to the task, or run `idea run` first", action)
	}
}

// termSafe drops escape sequences and control characters (all but newline and
// tab) from daemon text that came from a model or an agent's output, so it
// cannot move the cursor, retitle the window or rewrite what is on screen.
func termSafe(s string) string {
	s = termEscape.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
}

var termEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
