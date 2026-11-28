package workflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/gotest"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// Executable acceptance criteria (milestone 10, S1).
//
// An acceptance criterion may carry a `verify` shell command. The command is
// model output, so it is treated like the agent's own code: it runs only in the
// check sandbox (the build/tests image, --network none, check_timeout_seconds,
// no /repo mount) and never on the host. This file holds the three pieces that
// are not the sandbox run itself:
//
//   - the freeze: at plan approval the verify commands, and a digest of all of
//     them, are recorded, and the check phase runs THOSE, so a requirement
//     edited after approval cannot change what the change set is judged by;
//   - the per-criterion result, recorded at the check phase and read back at
//     apply, so recordAutomatedEvidence can write `pass` evidence;
//   - the entry list both of them and the tamper check share.
//
// Both records are an event whose payload is a blob (store.LatestEvent reads
// the newest), not a table: the harness already keeps append-only events and a
// blob store, and a verify command's history is exactly that.

const (
	// verifyFreezeAggregate/verifyFreezeEvent: one per plan approval, keyed on
	// the initiative. The aggregate types are deliberately not any that
	// store.ListEventsForInitiative joins, so the record stays out of "what
	// changed" and the activity feed.
	verifyFreezeAggregate = "verify_freeze"
	verifyFreezeEvent     = "verify_freeze.recorded"
	// verifyResultAggregate/verifyResultEvent: one per change set's check
	// phase, keyed on the change set.
	verifyResultAggregate = "verify_result"
	verifyResultEvent     = "verify_result.recorded"

	// verifiedByAutopilot is the VerifiedBy of evidence a command produced.
	verifiedByAutopilot = "autopilot"
	// verifyTailLines is how much of a verify command's output evidence keeps.
	verifyTailLines = 20
)

// frozenVerify is one criterion's verify command as plan approval recorded it.
type frozenVerify struct {
	Key string `json:"key"`
	// ID is the criterion's stable identity: its requirement and a hash of
	// metric, target and condition (criterionID). Key is an index, so reordering
	// a requirement's criteria would hand each one another's command; ID is what
	// the check phase matches on. Records written before ID existed have none and
	// are matched by Key.
	ID          string `json:"id,omitempty"`
	Requirement string `json:"requirement"`
	Command     string `json:"command"`
}

// verifyFreezeRecord is what plan approval writes.
type verifyFreezeRecord struct {
	// Digest is sha256 over every key and command, sorted by key: one value that
	// changes when any command does.
	Digest   string         `json:"digest"`
	Commands []frozenVerify `json:"commands"`
}

// verifyResult is one criterion's check-phase outcome.
type verifyResult struct {
	Key         string `json:"key"`
	Requirement string `json:"requirement"`
	Command     string `json:"command"`
	// Ran is false when the command never started (no sandbox image, the
	// sandbox would not launch); such a result is never a pass.
	Ran      bool `json:"ran"`
	ExitCode int  `json:"exit_code"`
	Passed   bool `json:"passed"`
	// Tail is the last verifyTailLines lines of the output, redacted.
	Tail string `json:"tail,omitempty"`
	// Frozen is true when Command came from the plan-approval record.
	Frozen bool `json:"frozen"`
	// Trusted is true when the command may become pass evidence: it was frozen,
	// or the initiative has no freeze record at all. A command that no approval
	// froze (a criterion added after the plan was approved) runs and is reported
	// but never passes, because the implementer's side could have written it.
	Trusted bool `json:"trusted"`
}

// verifyResultRecord is what a change set's check phase writes.
type verifyResultRecord struct {
	ChangeSetID string         `json:"change_set_id"`
	Results     []verifyResult `json:"results"`
}

// verifyEntry is one criterion the check phase will run.
type verifyEntry struct {
	Key         string
	Requirement string // REQ-n
	Index       int    // 0-based position in the requirement's criteria
	Command     string
	Frozen      bool
	Trusted     bool
}

// label is how a finding names the criterion: REQ-1 criterion 2.
func (v verifyEntry) label() string { return fmt.Sprintf("%s criterion %d", v.Requirement, v.Index+1) }

// verifyDigest is the digest freezeVerifyCommands records.
func verifyDigest(cmds []frozenVerify) string {
	sorted := append([]frozenVerify(nil), cmds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	h := sha256.New()
	for _, c := range sorted {
		h.Write([]byte(c.Key))
		h.Write([]byte{0})
		h.Write([]byte(c.Command))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// putRecord stores v as a JSON blob and appends an event naming it.
func (e *Engine) putRecord(ctx context.Context, aggregate, id, eventType, operation string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	blobs := e.snapshotConfig().blobs
	if blobs == nil {
		return fmt.Errorf("workflow: no blob store to record %s", eventType)
	}
	digest, err := blobs.Put(b)
	if err != nil {
		return err
	}
	return e.db.ApplyNoop(ctx, store.Event{
		AggregateType: aggregate, AggregateID: id, Actor: store.ActorOrchestrator,
		EventType: eventType, Operation: operation, PayloadDigest: digest,
	})
}

// getRecord reads the newest record of eventType on one aggregate into v and
// returns its blob digest; ok is false when there is none.
func (e *Engine) getRecord(ctx context.Context, aggregate, id, eventType string, v any) (digest string, ok bool, err error) {
	ev, found, err := e.db.LatestEvent(ctx, aggregate, id, eventType)
	if err != nil || !found {
		return "", false, err
	}
	blobs := e.snapshotConfig().blobs
	if blobs == nil {
		return "", false, fmt.Errorf("workflow: no blob store to read %s", eventType)
	}
	b, err := blobs.Get(ev.PayloadDigest)
	if err != nil {
		return "", false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return "", false, err
	}
	return ev.PayloadDigest, true, nil
}

// freezeVerifyCommands records every active requirement's verify commands and
// their digest. It runs at each plan approval, human or reviewer, just before
// the initiative reaches plan_approved; the newest record wins, so a revised
// and re-approved plan supersedes the earlier one. It records even when there
// are no commands, so a re-approval that dropped them does not leave the older
// ones in force.
func (e *Engine) freezeVerifyCommands(ctx context.Context, initiativeID string) error {
	reqs, err := e.db.ListRequirements(ctx, initiativeID)
	if err != nil {
		return err
	}
	rec := verifyFreezeRecord{Commands: []frozenVerify{}}
	for _, r := range reqs {
		if r.Status == domain.RequirementRemoved {
			continue
		}
		for i, ac := range r.AcceptanceCriteria {
			if !ac.MachineCheckable() {
				continue
			}
			rec.Commands = append(rec.Commands, frozenVerify{
				Key: domain.CriterionKey(r.ID, i), ID: criterionID(r.ID, r.AcceptanceCriteria, i),
				Requirement: r.Code, Command: strings.TrimSpace(ac.Verify),
			})
		}
	}
	rec.Digest = verifyDigest(rec.Commands)
	return e.putRecord(ctx, verifyFreezeAggregate, initiativeID, verifyFreezeEvent, rec.Digest, rec)
}

// criterionID is a criterion's identity that survives reordering: the
// requirement id, a hash of metric, target and condition, and which occurrence of
// that text it is (two identical criteria get #0 and #1).
func criterionID(requirementID string, acs []domain.AcceptanceCriterion, i int) string {
	h := func(ac domain.AcceptanceCriterion) string {
		sum := sha256.Sum256([]byte(ac.Metric + "\x00" + ac.Target + "\x00" + ac.Condition))
		return hex.EncodeToString(sum[:8])
	}
	want, n := h(acs[i]), 0
	for j := 0; j < i; j++ {
		if h(acs[j]) == want {
			n++
		}
	}
	return fmt.Sprintf("%s:%s#%d", requirementID, want, n)
}

// frozenSet is a plan approval's record, indexed both ways.
type frozenSet struct {
	byID, byKey map[string]frozenVerify
	recorded    bool
}

func (e *Engine) frozenVerifySet(ctx context.Context, initiativeID string) (frozenSet, error) {
	var rec verifyFreezeRecord
	_, ok, err := e.getRecord(ctx, verifyFreezeAggregate, initiativeID, verifyFreezeEvent, &rec)
	if err != nil || !ok {
		return frozenSet{}, err
	}
	fs := frozenSet{byID: map[string]frozenVerify{}, byKey: map[string]frozenVerify{}, recorded: true}
	for _, c := range rec.Commands {
		if c.ID != "" {
			fs.byID[c.ID] = c
		} else {
			fs.byKey[c.Key] = c // written before ID existed
		}
	}
	return fs, nil
}

// frozenVerifyCommands returns the commands the newest plan approval recorded,
// by criterion key. recorded is false when the initiative's plan was never
// approved through a path that records them (an initiative from before this
// existed): the check phase then runs the live commands.
func (e *Engine) frozenVerifyCommands(ctx context.Context, initiativeID string) (cmds map[string]frozenVerify, recorded bool, err error) {
	var rec verifyFreezeRecord
	_, ok, err := e.getRecord(ctx, verifyFreezeAggregate, initiativeID, verifyFreezeEvent, &rec)
	if err != nil || !ok {
		return nil, false, err
	}
	cmds = make(map[string]frozenVerify, len(rec.Commands))
	for _, c := range rec.Commands {
		cmds[c.Key] = c
	}
	return cmds, true, nil
}

// implementedRequirements are the requirements the change set's task
// implements, in edge order, without any that were removed.
func (e *Engine) implementedRequirements(ctx context.Context, cs *domain.ChangeSet) ([]domain.Requirement, error) {
	if cs.TaskID == "" {
		return nil, nil
	}
	edges, err := e.db.ListGraphEdgesFrom(ctx, cs.InitiativeID, "task", cs.TaskID)
	if err != nil {
		return nil, err
	}
	var out []domain.Requirement
	for _, edge := range edges {
		if edge.EdgeType != domain.EdgeImplements || edge.ToType != "requirement" {
			continue
		}
		req, err := e.db.GetRequirementByRef(ctx, cs.InitiativeID, edge.ToID)
		if err != nil {
			return nil, err
		}
		if req.Status == domain.RequirementRemoved {
			continue
		}
		out = append(out, *req)
	}
	return out, nil
}

// verifyEntries lists what the check phase runs for a change set: each verify
// command of each criterion of each requirement its task implements. A
// criterion whose command was frozen runs the frozen one; when the requirement's
// text has since changed, the second result is an advisory finding saying so.
// A criterion with no command, or marked manual, is not an entry.
func (e *Engine) verifyEntries(ctx context.Context, cs *domain.ChangeSet) ([]verifyEntry, []domain.Finding, error) {
	reqs, err := e.implementedRequirements(ctx, cs)
	if err != nil || len(reqs) == 0 {
		return nil, nil, err
	}
	frozen, err := e.frozenVerifySet(ctx, cs.InitiativeID)
	if err != nil {
		return nil, nil, err
	}
	var entries []verifyEntry
	var advisories []domain.Finding
	for _, r := range reqs {
		for i, ac := range r.AcceptanceCriteria {
			key := domain.CriterionKey(r.ID, i)
			live := ""
			if ac.MachineCheckable() {
				live = strings.TrimSpace(ac.Verify)
			}
			entry := verifyEntry{Key: key, Requirement: r.Code, Index: i}
			fz, ok := frozen.byID[criterionID(r.ID, r.AcceptanceCriteria, i)]
			if !ok {
				fz, ok = frozen.byKey[key]
			}
			switch {
			case ok:
				entry.Command, entry.Frozen, entry.Trusted = fz.Command, true, true
				if live != fz.Command {
					advisories = append(advisories, e.verifyChangedFinding(cs, entry, live))
				}
			case live == "":
				continue
			case frozen.recorded:
				// A plan was approved and this criterion was not in it: it runs, so
				// the report is complete, but it can never pass.
				entry.Command = live
				advisories = append(advisories, e.verifyUnfrozenFinding(cs, entry))
			default:
				entry.Command, entry.Trusted = live, true
			}
			entries = append(entries, entry)
		}
	}
	return entries, advisories, nil
}

// verifyChangedFinding is the advisory raised when a requirement's verify text
// is no longer what plan approval froze. The frozen command runs; the finding
// is what tells a human the requirement and the check have drifted apart.
func (e *Engine) verifyChangedFinding(cs *domain.ChangeSet, v verifyEntry, live string) domain.Finding {
	now := live
	if now == "" {
		now = "(no command)"
	}
	return domain.Finding{
		InitiativeID: cs.InitiativeID,
		TargetType:   "change_set",
		TargetID:     cs.ID,
		Severity:     domain.SeverityMedium,
		Confidence:   domain.ConfidenceHigh,
		Category:     "acceptance",
		Advisory:     true,
		Finding:      fmt.Sprintf("%s: the verify command changed after the plan was approved; the frozen one ran", v.label()),
		Evidence:     "frozen: " + e.redact(v.Command) + "\ncurrent: " + e.redact(now),
		Impact:       "the requirement no longer says what this change set was checked against",
		Recommendation: "if the new command is intended, re-approve the plan so it is frozen; " +
			"otherwise revert the requirement's verify text",
	}
}

// verifyUnfrozenFinding is the advisory for a verify command no plan approval
// froze: it ran, and it cannot become pass evidence.
func (e *Engine) verifyUnfrozenFinding(cs *domain.ChangeSet, v verifyEntry) domain.Finding {
	return domain.Finding{
		InitiativeID: cs.InitiativeID, TargetType: "change_set", TargetID: cs.ID,
		Severity: domain.SeverityMedium, Confidence: domain.ConfidenceHigh, Category: "acceptance", Advisory: true,
		Finding:        fmt.Sprintf("%s: this verify command was not frozen at plan approval; it ran but cannot pass the criterion", v.label()),
		Evidence:       "command: " + e.redactEvidence(v.Command),
		Impact:         "the criterion stays needs_manual, because the command was added or changed after the plan was approved",
		Recommendation: "re-approve the plan so the command is frozen, or verify the criterion by hand",
	}
}

// checkRawKey is the key a check finding's complete output is stored under in
// runDeterministicChecks' result: the category, except that every verify
// command shares the category "acceptance" and gets its own entry, named by the
// "criterion:" line its evidence starts with.
func checkRawKey(f domain.Finding) string {
	if f.Category != "acceptance" {
		return f.Category
	}
	if rest, ok := strings.CutPrefix(f.Evidence, "criterion: "); ok {
		key, _, _ := strings.Cut(rest, "\n")
		return "acceptance:" + key
	}
	return f.Category
}

// lastLines returns the final n lines of s.
func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\r\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// runVerifyChecks runs the change set's verify commands through checkCommand:
// the same sandbox as build and tests, so --network none, the configured or
// derived image, check_timeout_seconds, and no /repo mount. It reports each as
// a finding in category "acceptance" (a failing one is blocking, like a failing
// tests check), returns each command's complete output for the credential
// sweep, and records every result so ApplyChangeSet can turn a pass into
// evidence.
//
// The results are returned, not recorded: Execute records them after the
// credential sweep has read the complete output, so nothing derived from output
// that tripped it is ever stored.
func (e *Engine) runVerifyChecks(ctx context.Context, cs *domain.ChangeSet, workRoot string) ([]domain.Finding, bool, map[string]string, []verifyResult) {
	entries, advisories, err := e.verifyEntries(ctx, cs)
	if err != nil {
		// Fail closed: a change set whose acceptance checks cannot be listed has
		// not been checked.
		return []domain.Finding{{
			InitiativeID: cs.InitiativeID, TargetType: "change_set", TargetID: cs.ID,
			Severity: domain.SeverityHigh, Confidence: domain.ConfidenceHigh, Category: "acceptance",
			Finding:        "acceptance verify commands could not be read — FAIL",
			Evidence:       e.redact(err.Error()),
			Impact:         "deterministic check could not run",
			Recommendation: "re-execute; if this persists the harness database is unreadable",
			Disposition:    domain.DispositionRejected,
		}}, true, nil, nil
	}
	findings := append([]domain.Finding(nil), advisories...)
	raw := map[string]string{}
	blocked := false
	if len(entries) > 0 {
		if why := e.verifyImageMissing(cs.InitiativeID); why != "" {
			// Not a failure of the code: nothing can run the commands. Build and
			// tests fail closed here because they are the project's own checks;
			// a verify command is model output on a project that may have no
			// toolchain at all (the demo's), and refusing every change set for
			// want of an image would strand it. The criteria stay needs_manual,
			// which is what they were before, and nothing ran on the host.
			return append(findings, domain.Finding{
				InitiativeID: cs.InitiativeID, TargetType: "change_set", TargetID: cs.ID,
				Severity: domain.SeverityMedium, Confidence: domain.ConfidenceHigh, Category: "acceptance",
				Advisory: true,
				Finding:  fmt.Sprintf("%d acceptance verify command(s) were not run: no sandbox image", len(entries)),
				Evidence: why,
				Impact:   "the criteria stay needs_manual; nothing was run, and nothing is ever run on the host",
				Recommendation: "set check.image in harness.yaml (a toolchain image such as golang:1.25 or node:22) " +
					"so the verify commands can run in the check sandbox",
			}), false, raw, nil
		}
	}
	results := make([]verifyResult, 0, len(entries))
	for _, v := range entries {
		var rc checkRaw
		desc := fmt.Sprintf("acceptance criterion %s verify passes", v.label())
		// A command saved with Windows line endings would otherwise run with a
		// stray \r on each line, and scanShell would read the \r as an
		// operator the fence cannot keep apart.
		cmdText := strings.ReplaceAll(v.Command, "\r\n", "\n")
		runCmd, goJSON, fence, unfenceable := cmdText, false, "", false
		if j, ok := injectGoTestJSON(cmdText); ok {
			// test2json gives an exact per-test result, which is what lets a
			// filter that matched nothing (exit 0, nothing run) be told from a pass.
			runCmd, goJSON = j, true
			// Later segments of a compound command (`&& go run ./cmd/check`)
			// print into the same stream, and the code they run is the agent's:
			// it could print lines shaped like test2json events. The leading
			// go test is fenced with a per-run random marker, and only events
			// before it are trusted.
			fenced, marker, how := fenceGoTestJSON(j)
			switch how {
			case fenceSet:
				runCmd, fence = fenced, marker
			case fenceUnsafe:
				unfenceable = true
			}
		}
		f := e.checkCommand(ctx, cs, workRoot, "acceptance", "check.image", desc, runCmd, detectedCommand{}, &rc)
		header := "criterion: " + v.Key + "\nrequirement: " + v.label() + "\ncommand: " + e.redactEvidence(v.Command) + "\n"
		noTests := ""
		output := rc.Output
		if rc.Ran {
			events, trusted := splitGoTestFence(rc.Output, fence)
			switch {
			case fence != "" && trusted:
				// Only go test's own stream is decoded as events. What later
				// segments printed is shown and swept as plain text, so a line
				// they forged cannot read as a test result in the evidence.
				_, rest, _ := strings.Cut(rc.Output, fence+"\n")
				output = goTestDisplay(events) + rest
			case goJSON:
				output = goTestDisplay(rc.Output)
			}
			if f.Severity == domain.SeverityObservation {
				if unfenceable {
					// A later segment that reads go test's stream (a pipe)
					// controls all of the output: nothing in it is go test's for sure.
					noTests = "no tests ran: go test is piped into another command, so its result cannot be confirmed; " +
						"run go test on its own or join the next command with &&"
				} else if goJSON && trusted && !gotest.LooksLikeJSON(events) {
					// go test -json exited 0 yet printed no event (before the
					// marker, when fenced): its stdout went somewhere else
					// (> out.txt, >&2), so nothing shows a test ran, and whatever
					// a later segment prints cannot stand in for it.
					noTests = "no tests ran: go test's output was redirected, so its result cannot be confirmed; " +
						"let go test print to stdout"
				} else if fence != "" && !trusted {
					// The group always prints the marker before the next
					// operator runs; without it the stream cannot be told apart.
					noTests = "no tests ran: the go test output could not be told apart from the rest of the command's"
				} else {
					noTests = noTestsRan(cmdText, events, goJSON)
				}
			}
			exitLine := fmt.Sprintf("exit code %d", rc.ExitCode)
			if strings.Contains(f.Evidence, "timed out after") {
				for _, l := range strings.Split(f.Evidence, "\n") {
					if strings.HasPrefix(l, "timed out after ") {
						exitLine = l
						break
					}
				}
			}
			if noTests != "" {
				f.Severity = domain.SeverityHigh
				f.Finding = desc + " — FAIL"
				f.Disposition = domain.DispositionRejected
				f.Impact = "deterministic check failed"
				exitLine += "\n" + noTests
			}
			f.Evidence = header + rc.Prefix + exitLine + "\n" + e.verifyTail(output)
			// The sweep reads the decoded text, not test2json's escaped lines.
			raw["acceptance:"+v.Key] = output
		} else {
			f.Evidence = header + f.Evidence
		}
		if f.Severity.Blocking() {
			blocked = true
			f.Recommendation = "make the criterion's verify command exit 0 and actually run a test (it runs in the check sandbox with no network), or fix the code it checks, and re-execute"
		}
		findings = append(findings, f)
		results = append(results, verifyResult{
			Key: v.Key, Requirement: v.Requirement, Command: v.Command, Frozen: v.Frozen, Trusted: v.Trusted,
			Ran: rc.Ran, ExitCode: rc.ExitCode,
			Passed: rc.Ran && rc.ExitCode == 0 && !f.Severity.Blocking(),
			Tail:   e.verifyTail(output),
		})
	}
	return findings, blocked, raw, results
}

// recordVerifyResults writes the results ApplyChangeSet reads back. Execute
// calls it once the credential sweep has passed over the raw output.
func (e *Engine) recordVerifyResults(ctx context.Context, cs *domain.ChangeSet, results []verifyResult) {
	if len(results) == 0 {
		return
	}
	rec := verifyResultRecord{ChangeSetID: cs.ID, Results: results}
	if err := e.putRecord(ctx, verifyResultAggregate, cs.ID, verifyResultEvent, cs.HumanID, rec); err != nil && e.log != nil {
		// Not fatal: without the record a passing verify is simply not turned
		// into evidence, and the criterion stays needs_manual.
		e.log.Warn("could not record verify results", "change_set", cs.HumanID, "error", err)
	}
}

// verifyTailBytes caps a stored output tail.
const verifyTailBytes = 2000

// verifyTail is the redacted last verifyTailLines lines of out, byte-capped. The
// whole output is redacted FIRST and cut after: a multi-line secret (a PEM key)
// longer than the tail would otherwise lose its BEGIN line to the cut and leave a
// body no pattern recognizes.
func (e *Engine) verifyTail(out string) string {
	return truncateOutputN(lastLines(e.redactEvidence(out), verifyTailLines), verifyTailBytes)
}

var noTestsRe = regexp.MustCompile(`(?i)no tests? (to run|found|ran|were found|collected)|collected 0 items|ran 0 tests|0 tests? (found|ran)|no test files`)

// somethingPassed is text evidence that a test ran and passed: a go package
// line (`ok  \tpkg`) or a verbose `--- PASS`. `?   pkg [no test files]` for one
// package next to an `ok` for another is a pass, not "no tests ran". An `ok`
// line that itself says `[no tests to run]` (what -run matching nothing prints)
// is not evidence.
func somethingPassed(output string) bool {
	for _, l := range strings.Split(output, "\n") {
		if strings.Contains(l, "--- PASS") {
			return true
		}
		if len(l) > 2 && l[:2] == "ok" && (l[2] == ' ' || l[2] == '\t') && !strings.Contains(l, "[no tests to run]") {
			return true
		}
	}
	return false
}

// goTestFencePrefix starts the marker fenceGoTestJSON prints after the leading
// go test of a compound verify command.
const goTestFencePrefix = "IDEA_HARNESS_GO_TEST_END_"

// fenceHow says what fenceGoTestJSON did with a command.
type fenceHow int

const (
	// fenceNone: a single command, nothing after go test to fence off.
	fenceNone fenceHow = iota
	// fenceSet: the leading go test now prints the marker when it ends.
	fenceSet
	// fenceUnsafe: go test is followed by something that cannot be fenced
	// (a pipe, whose next command reads the marker), so its stream must
	// not be trusted at all.
	fenceUnsafe
)

// fenceGoTestJSON wraps the leading go test segment of a compound command so
// it prints a random marker line when it ends, keeping its exit status for the
// operator that follows: `go test X -json && rest` becomes
// `exec 2>&1; { go test X -json; rc=$?; printf '%s\n' MARKER; (exit $rc); } && rest`.
// Only stdout before the marker is go test's own stream; the marker is new per
// run, so code a later segment runs cannot have known it when it was written.
// Only the sequencing operators && || ; and newline are fenced, all of which
// run the next command after the group has printed its marker, and only when
// no later segment has anything scanShell refuses (a lone & would background
// the group). Anything else (a pipe, or an operator scanShell learns later)
// is fenceUnsafe. The fence separates go test from later segments only: the
// test binary itself is the agent's code too, and the marker is not hidden
// from it, so this is no boundary against a test that lies about itself
// (verify_hollow and the tamper findings are).
func fenceGoTestJSON(cmd string) (string, string, fenceHow) {
	idx, ok := scanShell(cmd)
	if !ok || idx < 0 {
		return cmd, "", fenceNone
	}
	rest := cmd[idx:]
	switch {
	case strings.HasPrefix(rest, "&&"), strings.HasPrefix(rest, "||"),
		strings.HasPrefix(rest, ";"), strings.HasPrefix(rest, "\n"):
	default:
		return cmd, "", fenceUnsafe
	}
	// Every later segment must be free of what scanShell refuses, a lone &
	// above all: `{ group; } && true & forge` backgrounds the whole group,
	// so the forged line can print before the marker.
	for tail := rest; tail != ""; {
		n := 1
		if strings.HasPrefix(tail, "&&") || strings.HasPrefix(tail, "||") {
			n = 2
		}
		tail = tail[n:]
		j, ok := scanShell(tail)
		if !ok {
			return cmd, "", fenceUnsafe
		}
		if j < 0 {
			break
		}
		tail = tail[j:]
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return cmd, "", fenceUnsafe
	}
	marker := goTestFencePrefix + hex.EncodeToString(b[:])
	seg := strings.TrimRight(cmd[:idx], " \t")
	// exec 2>&1 first: the check sandbox reads the container's stdout and
	// stderr as two streams that docker logs merges with no ordering promise
	// between them, so a later segment's line on stderr could land before
	// the marker. With one stream, order is the order of the writes, and no
	// process is left holding the old stderr.
	return "exec 2>&1; { " + seg + "; __ih_rc=$?; printf '%s\\n' '" + marker + "'; (exit $__ih_rc); } " + rest, marker, fenceSet
}

// splitGoTestFence returns the part of out that go test itself printed and
// whether it can be trusted as go test's: all of out when there is no fence,
// the text before the marker when the marker is there, and ("", false) when a
// fence was set but its marker never came out.
func splitGoTestFence(out, fence string) (string, bool) {
	if fence == "" {
		return out, true
	}
	before, _, found := strings.Cut(out, fence+"\n")
	if !found {
		return "", false
	}
	return before, true
}

// noTestsRan says why a command that exited 0 did not actually run a test, or "".
// A criterion whose test the implementer never wrote is the default way for a
// verify to "pass": go test -run matching nothing exits 0.
func noTestsRan(cmd, output string, goJSON bool) string {
	// Without -json (a command that is not a simple go test at the front)
	// the text check is all there is. A redirected -json stream is failed
	// by the caller before this is reached.
	if !goJSON || !gotest.LooksLikeJSON(output) {
		if noTestsRe.MatchString(output) && !somethingPassed(output) {
			return "no tests ran: the output says no tests were found or run"
		}
		return ""
	}
	if seg, ok := leadingShellSegment(cmd); ok {
		cmd = seg // a later segment's own -run is not go test's
	}
	pattern, hasRun := goRunPattern(cmd)
	var re *regexp.Regexp
	if hasRun {
		top, _, _ := strings.Cut(pattern, "/")
		re, _ = regexp.Compile(top)
	}
	ran := 0
	for _, r := range gotest.Results(output) {
		if r.Status != "passed" {
			continue
		}
		name, _, _ := strings.Cut(r.Name, "/")
		if re == nil || re.MatchString(name) {
			ran++
		}
	}
	switch {
	case ran > 0:
		return ""
	case hasRun:
		return fmt.Sprintf("no tests ran: no test matching -run %q passed", pattern)
	}
	return "no tests ran: no test passed"
}

// goRunPattern is the -run argument of a go test command.
func goRunPattern(cmd string) (string, bool) {
	f := strings.Fields(cmd)
	for i, w := range f {
		for _, flag := range []string{"-run", "--run", "-test.run"} {
			if w == flag && i+1 < len(f) {
				return strings.Trim(f[i+1], `"'`), true
			}
			if strings.HasPrefix(w, flag+"=") {
				return strings.Trim(strings.TrimPrefix(w, flag+"="), `"'`), true
			}
		}
	}
	return "", false
}

// goTestDisplay is the readable text of a `go test -json` stream: each event's
// output, then any plain (non-JSON) lines such as a build failure.
func goTestDisplay(out string) string {
	var b strings.Builder
	for _, ev := range gotest.Events(out) {
		b.WriteString(ev.Output)
	}
	for _, l := range gotest.PlainLines(out) {
		b.WriteString(l + "\n")
	}
	return b.String()
}

// verifyImageMissing returns why the check sandbox has no image to run verify
// commands in ("" when it has one): the same two sources checkCommand reads,
// check.image and the image derived from the project's toolchain markers.
func (e *Engine) verifyImageMissing(initiativeID string) string {
	if e.cfg.Check.Image != "" {
		return ""
	}
	derived, evidence := detectToolchainImage(e.rootFor(initiativeID))
	if derived != "" {
		return ""
	}
	return "check.image is not configured; " + evidence
}

// verifyResultsFor reads the results the change set's check phase recorded,
// by criterion key, and the digest of the record.
func (e *Engine) verifyResultsFor(ctx context.Context, changeSetID string) (map[string]verifyResult, string, error) {
	var rec verifyResultRecord
	digest, ok, err := e.getRecord(ctx, verifyResultAggregate, changeSetID, verifyResultEvent, &rec)
	if err != nil || !ok {
		return nil, "", err
	}
	out := make(map[string]verifyResult, len(rec.Results))
	for _, r := range rec.Results {
		out[r.Key] = r
	}
	return out, digest, nil
}

// verifyEvidenceNote is the Note of a machine-passed criterion:
// "<cmd> → exit <n>: <last 20 lines, redacted>".
func (e *Engine) verifyEvidenceNote(r verifyResult) string {
	// r.Tail was redacted whole before it was cut; it is not cut again here.
	return fmt.Sprintf("%s → exit %d: %s", e.redactEvidence(r.Command), r.ExitCode, r.Tail)
}
