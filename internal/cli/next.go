package cli

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// nextFlags is the flag spec for `idea next`.
var nextFlags = flagSpec{"--until-human": flagBool}

const (
	// operationPollInterval is how often the --until-human loop asks whether the
	// step it started has finished.
	operationPollInterval = 500 * time.Millisecond
	// operationTimeout bounds how long the CLI waits on one automatable step
	// (the step itself goes on; this only stops waiting). A hosted model's
	// step takes minutes; a local model's (Ollama on a laptop) took 13 minutes
	// to write and review one PRD in a real run, so the wait allows an hour.
	operationTimeout = 60 * time.Minute

	// maxAutomaticSteps stops a loop that keeps being handed the same action
	// without the initiative moving.
	maxAutomaticSteps = 50
)

// How long to wait before saying anything while an operation runs, and how
// often after that. A demo-provider step finishes in well under a second, so
// these never fire on the no-key path; they exist for the model-backed one,
// where the only signal used to be a cursor.
//
// var, not const, so a test can drive the reporting without waiting 20 seconds
// for it. Nothing in the product reassigns them.
var (
	progressNoteAfter = 20 * time.Second
	progressNoteEvery = 30 * time.Second
)

// cmdNext drives the "continue until I'm needed" loop (§52, Track C): it runs
// the next automatable step (advance / execute / verify) and stops at a human
// judgment point (review / apply / resolve / done).
//
// With --until-human it keeps going instead of stopping after one step, waiting
// for each asynchronous step to finish before asking what is next. That is what
// takes the documented path from 13 commands to 8: the engine already knows the
// sequence, and the human still decides every judgment point. `idea new` is
// deliberately NOT made to drive on its own — that would spend model budget
// through design and implementation before anyone has read the PRD.
func cmdNext(a cmdArgs, stdout, stderr io.Writer) error {
	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, nil)
	if err != nil {
		return err
	}
	return nextLoop(c, projectID, iniID, a.flags.has("--until-human"), "", nil, false, stdout, stderr)
}

// nextLoop is cmdNext on a resolved initiative; `idea run` shares it.
// gateExit (set by `idea run`) turns a stop at a change set waiting for review
// into exit 5 (gate_unmet).
// note, when set, rides the first `execute` step the loop takes (the note path
// `idea run --note` reaches); it is spent once, so a later task starts clean.
// noteUsed, when not nil, is set once the note went out with an execute.
func nextLoop(c *client, projectID, iniID string, untilHuman bool, note string, noteUsed *bool, gateExit bool, stdout, stderr io.Writer) error {
	flags := parsedFlags{bools: map[string]bool{"--until-human": untilHuman}}

	previous := ""
	for step := 0; ; step++ {
		next, err := nextAction(c, projectID, iniID)
		if err != nil {
			return err
		}
		action := next.Action

		automatable := action == "advance" || action == "execute" || action == "verify" || action == "start"
		if !flags.has("--until-human") || !automatable {
			if action == "execute" && note != "" && noteUsed != nil {
				*noteUsed = true
			}
			return reportNextAction(c, projectID, iniID, next, note, gateExit, stdout, stderr)
		}

		// The same action twice in a row means the step ran and changed
		// nothing, which is not a failure -- it is the loop reaching something
		// only a human can supply. The ordinary case is `verify`: the gate runs
		// clean but the initiative stays unverified until someone records
		// evidence, so without this the loop would run the gate until its step
		// budget ran out and then blame the initiative.
		if action == previous {
			return reportStalledAction(c, projectID, iniID, action, stdout)
		}
		previous = action

		if step >= maxAutomaticSteps {
			return fmt.Errorf("stopped after %d automatic steps; the initiative is still asking to %q — run `idea status` to see why", maxAutomaticSteps, action)
		}

		if err := runAutomaticStep(c, projectID, iniID, action, note, stdout, stderr); err != nil {
			return err
		}
		if action == "execute" {
			if note != "" && noteUsed != nil {
				*noteUsed = true
			}
			note = ""
		}
	}
}

// nextStep is the daemon's answer: the action token, plus the failure reason
// that only accompanies `failed`. The reason travels with the token rather than
// being fetched again by whoever renders it -- a second GET would add a round
// trip and a second way for this to fail.
type nextStep struct {
	Action        string `json:"action"`
	FailureReason string `json:"failure_reason"`
	// ChangeSetLabel is the CHG-n of a "review <ref>"/"apply <ref>" step whose
	// ref is a full id. The daemon prescribes the full id when two initiatives
	// share a CHG number (so the command resolves), and a 32-character hash is
	// not something to show a person without the number they know it by.
	ChangeSetLabel string `json:"-"`
}

// nextAction asks the daemon what the initiative needs next.
func nextAction(c *client, projectID, iniID string) (nextStep, error) {
	var out nextStep
	if err := c.do("GET", initiativeResource(projectID, iniID, "next"), nil, &out); err != nil {
		return nextStep{}, err
	}
	for _, p := range []string{"review ", "apply "} {
		if ref, ok := strings.CutPrefix(out.Action, p); ok && !isChangeRef(ref) {
			var cs cliChangeSet
			if err := c.do("GET", changeSetResource(projectID, ref, ""), nil, &cs); err == nil {
				out.ChangeSetLabel = cs.HumanID
			}
		}
	}
	return out, nil
}

// changeSetShown is how a next-step names a change set: its CHG-n, with the
// full id after it only when that is what the command needs.
func changeSetShown(step nextStep, ref string) string {
	if step.ChangeSetLabel != "" {
		return code(step.ChangeSetLabel) + " " + muted("("+ref+")")
	}
	return code(ref)
}

// runAutomaticStep performs one automatable step and, for the asynchronous ones,
// waits for it to finish so the caller can ask what is next.
func runAutomaticStep(c *client, projectID, iniID, action, note string, stdout, stderr io.Writer) error {
	switch action {
	case "verify":
		// Synchronous: the response is the result.
		// Not a failure here: an unmet gate is exactly the human judgment
		// point this loop exists to stop at.
		return runVerify(cmdArgs{}, stdout, stderr, false)
	case "advance", "execute", "start":
		fmt.Fprintln(stdout, muted("→ ")+action+muted(" …"))
		var out map[string]string
		var body any
		if action == "execute" && note != "" {
			body = map[string]any{"note": note}
		}
		if err := c.do("POST", initiativeResource(projectID, iniID, action), body, &out); err != nil {
			return err
		}
		if action == "execute" {
			printExecutorResolution(out, stdout)
		}
		opID := out["operation_id"]
		if opID == "" {
			// Nothing to wait on; let the next round decide.
			return nil
		}
		return waitForOperation(c, projectID, iniID, opID, stdout)
	default:
		return fmt.Errorf("cannot run %q automatically", action)
	}
}

// waitIfRequested is the shared half of `--wait`, opt-in on every long action
// that otherwise returns a handle immediately (advance/execute/apply/revert).
//
// `idea new` blocks and streams progress by default while these return
// instantly — a real inconsistency, but flipping `idea new`'s own default
// would reopen the exact race its own doc comment describes fixing (the
// README's own quick start: the very next command used to see the initiative
// still `running`). So both defaults stay: `idea new` waits unless told
// `--no-wait`, everything else returns a handle unless told `--wait` — but
// every long action now understands the same `--wait`/`--no-wait`
// vocabulary, and `idea new --wait` is accepted too (a no-op restating its
// own default), so a script can spell "wait for this" the same way everywhere
// rather than needing to know which commands default which way.
//
// iniID may be "" when the caller has no initiative id in hand (apply/revert
// resolve a change set, not an initiative) -- waitForOperation's own use of it
// is best-effort (a nicer failure message), and degrades to a generic one.
func waitIfRequested(a cmdArgs, c *client, projectID, iniID, opID string, stdout io.Writer) error {
	if opID == "" || !a.has("--wait") {
		return nil
	}
	fmt.Fprintln(stdout, muted("waiting… (")+bold("idea watch")+muted(" follows it from another terminal; ^C returns you to the shell without cancelling it)"))
	return waitForOperation(c, projectID, iniID, opID, stdout)
}

// waitForOperation polls one operation to a terminal state. A failed operation
// is an error here rather than a silent continue: the loop must not carry on
// past a step that did not do what it said.
func waitForOperation(c *client, projectID, iniID, opID string, stdout io.Writer) error {
	started := time.Now()
	deadline := started.Add(operationTimeout)
	nextNote := started.Add(progressNoteAfter)
	for {
		var op struct {
			Status string `json:"status"`
			Type   string `json:"type"`
			// Stage (C3, wave 3 contract) is the engine's current step, e.g.
			// "Writing the PRD", "Agent running TASK-2". Printed in place of a
			// bare "still working…" below, when the daemon has one to report.
			Stage string `json:"stage"`
		}
		if err := c.do("GET", operationResource(opID, ""), nil, &op); err != nil {
			return err
		}
		switch op.Status {
		case "succeeded":
			return nil
		case "failed":
			// domain.Operation carries no error text, so the operation row
			// cannot say why. The initiative can: ask /next once, and if it
			// reports `failed` render the reason the daemon is already holding.
			//
			// Without this the fix does not fire on the path it was written
			// for. A failure that happens *inside* the --until-human loop is
			// caught here, before the loop re-asks /next, so the README's own
			// documented 401 produced "advance_initiative failed — run `idea
			// logs`" and the reason went unmentioned until a second, bare
			// `idea next`.
			step, nerr := nextAction(c, projectID, iniID)
			if nerr == nil && step.Action == "failed" {
				return failedInitiativeError(step.FailureReason)
			}
			// A spending-cap stop fails the operation but parks the initiative
			// (budget_exceeded): nothing broke, the money ran out. It read
			// "run_initiative failed" with exit 9; it is a gate a person
			// opens, exit 5, as docs/configuration.md says (UX pass 2026-12).
			if nerr == nil && step.Action == "resolve budget" {
				return errorf(kindGateUnmet, "stopped at the spending cap: `idea budget --set <usd>` raises it and returns the initiative to where it stopped")
			}
			return errorf(kindRunFailed, "%s failed — run `idea watch --log` for details", op.Type)
		case "cancelled":
			return errorf(kindRunFailed, "%s was cancelled", op.Type)
		}
		// A model call that hangs is indistinguishable from one that is merely
		// slow, and both looked like `working…` forever. The provider client
		// allows 5 minutes per attempt (30 for a local model) and the engine
		// retries three times, so a black-holing endpoint produces ~15 minutes
		// (~90 locally) of total silence before anything is written anywhere
		// the user looks -- hence these progress notes.
		if now := time.Now(); now.After(nextNote) {
			label := "still working…"
			if op.Stage != "" {
				label = op.Stage + "…"
			}
			fmt.Fprintf(stdout, "%s\n", muted(fmt.Sprintf(
				"  %s %s elapsed (gives up at %s; `idea cancel %s` stops it)",
				label, now.Sub(started).Round(time.Second), operationTimeout, opID)))
			nextNote = now.Add(progressNoteEvery)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not finish within %s; it may still be running — `idea watch` follows it, `idea cancel %s` stops it",
				op.Type, operationTimeout, opID)
		}
		time.Sleep(operationPollInterval)
	}
}

// reportStalledAction explains an automatable step that ran without moving the
// initiative, in terms of what the human owes it. Exits 0: waiting on a person
// is the loop working, not failing.
func reportStalledAction(c *client, projectID, iniID, action string, stdout io.Writer) error {
	if action != "verify" {
		fmt.Fprintln(stdout, bold("Next:")+" "+action+" "+muted("ran without changing anything — `idea status` shows where it is"))
		return nil
	}

	// Name the requirements still missing evidence, so the reader does not have
	// to go find them.
	var out struct {
		Coverage []cliCoverage `json:"coverage"`
	}
	if err := c.do("POST", initiativeResource(projectID, iniID, "verify"), map[string]any{}, &out); err != nil {
		return err
	}
	var pending []string
	for _, cov := range out.Coverage {
		if cov.Status == "waived" {
			continue // waived is out of scope, not awaiting evidence
		}
		if cov.Pass < cov.Total || cov.NeedsManual > 0 {
			pending = append(pending, cov.Code)
		}
	}
	if len(pending) == 0 {
		fmt.Fprintln(stdout, bold("Next:")+" verify — "+muted("`idea run` shows what the gate is waiting on"))
		return nil
	}
	fmt.Fprintln(stdout, bold("Next:")+" record verification evidence for "+code(strings.Join(pending, ", ")))
	fmt.Fprintln(stdout, muted("  idea verify "+pending[0]+" --pass --note \"<how you checked>\""))
	return errorf(kindGateUnmet, "verification incomplete: %s still need evidence", strings.Join(pending, ", "))
}

// reportNextAction takes the next step. Despite the name it is not a renderer:
// the first three arms RUN the thing they name, which is what makes `idea next`
// a driver. Everything it does not run is delegated to renderNextAction.
//
// The split exists because `idea new` needs the reporting half and must not
// have the running half: routing its tail through this function would have made
// a successful `idea new` POST /advance and start the M2 pipeline, spending
// model budget through design before anyone read the PRD -- the thing the
// comment at the top of this file says the CLI deliberately does not do.
func reportNextAction(c *client, projectID, iniID string, step nextStep, note string, gateExit bool, stdout, stderr io.Writer) error {
	switch step.Action {
	case "start":
		// A captured draft: `idea run` starts it, as every hint says. Without
		// this it fell to "workflow running" (red-team review).
		return runAutomaticStep(c, projectID, iniID, "start", "", stdout, stderr)
	case "advance":
		return cmdAdvance(cmdArgs{}, stdout, stderr)
	case "execute":
		return cmdExecute(executeArgs(note), stdout, stderr)
	case "verify":
		// An unmet gate exits 5 (gate_unmet), as docs/cli.md and the
		// greenfield demo promise, so `idea run` is usable in a script. It
		// exited 0, and a script read unverified work as success (UX pass
		// 2026-12).
		return runVerify(cmdArgs{}, stdout, stderr, true)
	}
	if err := renderNextAction(step, stdout); err != nil {
		return err
	}
	// Outcome drift is something to know while taking the next step --
	// most of all once the initiative is `done` and its metrics are the
	// only thing still moving. Never a step of its own.
	printOutcomeNote(c, projectID, iniID, "", stdout)
	if gateExit {
		// Only `idea run` turns a stop at a review into exit 5; `idea next`
		// stops there cleanly (exit 0), as its loop documents.
		return reviewGateError(step)
	}
	return nil
}

// reviewGateError is the exit status for `idea run` stopped at a change set
// waiting for a person's review: exit 5 (gate_unmet), as docs/cli.md promises
// for a run that ended on something a person decides. It exited 0, so a script
// read a run that stopped for review as finished. nil for any other step.
func reviewGateError(step nextStep) error {
	id, ok := strings.CutPrefix(step.Action, "review ")
	if !ok {
		return nil
	}
	return &cliError{kind: kindGateUnmet, err: fmt.Errorf("stopped at a change set that waits for your review: %s", id),
		hint: "`idea approve " + id + "` approves it (or `idea approve " + id + " --accept-findings`); `idea inbox` lists everything that needs you"}
}

// renderNextAction prints the guidance for a step nothing will take on its own.
// It writes and returns; it never changes state.
func renderNextAction(step nextStep, stdout io.Writer) error {
	action := step.Action
	switch {
	case strings.HasPrefix(action, "review "):
		id := strings.TrimPrefix(action, "review ")
		fmt.Fprintln(stdout, bold("Next:")+" review "+changeSetShown(step, id))
		// Two lines, like the judgment arms. `idea review <id> approve` runs the
		// adversarial reviewer and approves only if it passes -- and on a real
		// model it often does not, after which the deny gate refuses outright.
		// Naming only the first command left the one command this arm offered
		// refused, with nothing else named: the live-lock the keyed magic path hit
		// every run.
		line := func(cmd, what string) {
			fmt.Fprintln(stdout, "  "+bold(cmd)+"  "+muted(what))
		}
		line("idea approve "+id, "review it, and approve if it passes")
		line("idea approve "+id+" --accept-findings", "accept it, findings and all")
	case strings.HasPrefix(action, "apply "):
		id := strings.TrimPrefix(action, "apply ")
		fmt.Fprintln(stdout, bold("Next:")+" apply "+changeSetShown(step, id)+" — "+muted("idea approve "+id+" --apply"))
	case strings.HasPrefix(action, "resolve"):
		// Prefix, not equality. The token gained an argument naming *why* the
		// initiative is parked, and an exact-match arm would have gone dead and
		// dropped every one of these states into the default branch -- which
		// says the workflow is running. That is worse than the bug being fixed.
		reportJudgment(strings.TrimSpace(strings.TrimPrefix(action, "resolve")), stdout)
	case strings.HasPrefix(action, "gate "):
		// Autopilot decides this one; nothing to type.
		fmt.Fprintln(stdout, bold("Next:")+" autopilot is gating "+code(strings.TrimPrefix(action, "gate "))+muted(" — idea watch follows it"))
	case action == "parked":
		fmt.Fprintln(stdout, warn("autopilot parked work it could not finish")+muted(" — idea status says which task and why"))
	case action == "done":
		fmt.Fprintln(stdout, ok("✓ initiative complete"))
	case action == "release":
		fmt.Fprintln(stdout, ok("✓ initiative complete")+muted(" — its release branch waits for you to merge it"))
		line := func(cmd, what string) { fmt.Fprintln(stdout, "  "+bold(cmd)+"  "+muted(what)) }
		line("idea release show", "what it changes")
		line("idea release approve", "merge it into the start branch (--pr opens a pull request instead)")
		return errorf(kindGateUnmet, "the release waits for you: `idea release approve` merges it")
	case action == "failed":
		// Returned, not printed: main.go turns a returned error into `idea:
		// <err>` on stderr and exit 1, and a failed initiative is not a state a
		// script should read as success.
		return failedInitiativeError(step.FailureReason)
	default: // running
		// `idea watch` was the only pointer here and it needs a TTY
		// (cmdWatch -> Bubble Tea -> /dev/tty), so from a script this branch
		// named a command that cannot run. `idea status` leads because it works
		// anywhere; watch is still offered. Other commands still point at watch
		// on their own success paths -- advance.go:52 -- which is fine there and
		// out of scope here.
		fmt.Fprintln(stdout, muted("workflow running — `idea status` shows where it is, `idea watch` follows it live"))
	}
	return nil
}

// reportJudgment names the command that actually moves an initiative parked on a
// human. It used to name `idea decisions` for every case, which prints "No
// decisions yet." in the one that matters -- the findings live under
// `idea reviews`, and no CLI command could act on any of it.
//
// The advice differs per reason, and getting it wrong is not cosmetic:
// approve-plan on a plan whose dependencies never resolved would set
// plan_approved over a graph known to be incomplete and leave the blocking
// finding undisposed, wedging the completion gate later.
func reportJudgment(reason string, stdout io.Writer) {
	line := func(cmd, what string) {
		fmt.Fprintln(stdout, "  "+bold(cmd)+"  "+muted(what))
	}
	switch reason {
	case "prd":
		fmt.Fprintln(stdout, bold("Next:")+" the PRD review did not converge — "+muted("idea inbox --kind reviews")+muted(" lists the findings"))
		// "accept ... and move to design" promised more than approve does:
		// cmdApprove posts and prints `next: idea next --until-human`, so the
		// command's own output contradicted this line one step earlier.
		line("idea approve PRD", "accept the PRD as it stands; `idea run` then moves to design")
		line("idea reject PRD", "regenerate it from the findings (may not converge either)")
	case "prd-gate":
		// autopilot.prd_gate: the PRD passed its review; nothing is open.
		fmt.Fprintln(stdout, bold("Next:")+" the PRD passed its review and waits for your approval "+muted("(autopilot.prd_gate)"))
		line("idea approve PRD", "approve it; autopilot carries on by itself")
		line("idea reject PRD", "regenerate it instead")
	case "plan-gate":
		// autopilot.plan_gate: the plan passed its review; nothing is open.
		fmt.Fprintln(stdout, bold("Next:")+" the plan passed its review and waits for your approval "+muted("(autopilot.plan_gate)"))
		line("idea show plan", "read it first")
		line("idea approve PLAN", "approve it; autopilot carries on by itself")
		line("idea reject PLAN", "regenerate it instead")
	case "plan-dependencies":
		fmt.Fprintln(stdout, bold("Next:")+" the execution plan has unresolved task dependencies — "+muted("idea show tasks")+muted(" shows the order"))
		// Deliberately only one option. The API refuses approve-plan on this
		// reason -- the undisposed plan_dependency finding is the guard keeping
		// an incomplete graph out of `complete` -- so offering it would name a
		// command that 409s.
		line("idea reject PLAN", "regenerate the plan")
	case "plan":
		fmt.Fprintln(stdout, bold("Next:")+" the plan review raised blocking findings — "+muted("idea inbox --kind reviews")+muted(" lists them"))
		line("idea reject PLAN ", "regenerate the plan from the findings")
		// This used to read "re-run the plan review (it can block again)", and
		// that was honest about a defect rather than a feature: ApprovePlan
		// re-ran the adversarial review, so whether it escaped depended on the
		// model not raising a blocking finding this time. DX audit 7 observed it
		// blocking eleven consecutive times on a real provider, with no route to
		// plan_approved from any surface. It is now a terminal accept, matching
		// `idea approve` on the PRD half, so this line can promise an outcome.
		//
		// It can still be refused, and the refusals are 409s rather than silent
		// re-blocks. Reachable from THIS state: the plan carries a `critical`
		// deterministic finding -- a dependency cycle -- which no human can sign
		// off because nextReadyTask could never schedule it, and whose message
		// names revise-plan; a change set already exists, which names nothing
		// because nothing clears that state (see below); or the initiative is
		// running. The judgment-reason refusal is NOT reachable from here: this
		// branch is entered only when the reason already is plan_review, which
		// is exactly what the API accepts.
		//
		// `idea execute` is deliberately NOT offered, though it works from this
		// state. It is a one-way door: the blocking findings stay undisposed,
		// and the only routes that disposition them -- approve-plan,
		// revise-plan and reopen-phase -- all refuse once a change set exists.
		// One execute here therefore wedges the completion gate, which requires
		// no open blocking findings.
		line("idea approve PLAN", "accept the plan, findings and all, and move to Build")
	case "verification":
		fmt.Fprintln(stdout, bold("Next:")+" a requirement was failed after this initiative completed")
		line("idea verify <REQ-n> --pass|--fail --note \"<how you checked>\"", "record the evidence")
	case "budget":
		fmt.Fprintln(stdout, bold("Next:")+" this initiative reached its spending cap and stopped before the next model or agent call — "+muted("idea budget")+muted(" shows the meter"))
		// Raising the cap returns the initiative to where it stopped; the
		// step is then run again with `idea next`, which names it.
		line("idea budget <initiative> --set <usd>", "raise the cap; the initiative goes back to where it stopped")
	default:
		// A daemon older than the recorded reason, or an initiative parked
		// before it existed. Name where to look rather than a wrong command.
		fmt.Fprintln(stdout, bold("Next:")+" this initiative is waiting on your judgment — "+muted("idea status")+muted(" says why, ")+muted("idea inbox --kind reviews")+muted(" lists any findings"))
	}
}

// failedInitiativeError renders a failed initiative as an error naming both the
// cause and the way out.
//
// The reason is not always there to name. SetInitiativeStatus deliberately does
// not write failure_reason (store/repo.go:195), so anything that failed an
// initiative through it -- rather than through FailInitiative -- leaves the
// field empty. Rendering "failed: " in that case would replace one uninformative
// message with another, so the empty case gets its own text and still names the
// recovery.
func failedInitiativeError(reason string) error {
	// `idea status` leads, because retry is not always the right move: an
	// initiative can be `failed` while a change set still waits on review, and
	// re-running the pipeline is not what that needs.
	const recovery = "`idea status` shows where it is; `idea run --retry` re-runs it, `idea watch --log` has the full text"
	if strings.TrimSpace(reason) == "" {
		return errorf(kindRunFailed, "the initiative failed, and no reason was recorded — %s", recovery)
	}
	return errorf(kindRunFailed, "the initiative failed: %s — %s", reason, recovery)
}

// executeArgs is the argument set cmdExecute reads, carrying note as --note.
func executeArgs(note string) cmdArgs {
	if note == "" {
		return cmdArgs{}
	}
	return cmdArgs{flags: parsedFlags{values: map[string]string{"--note": note}}}
}
