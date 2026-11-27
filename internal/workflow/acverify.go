package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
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
	Key         string `json:"key"`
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
				Key: domain.CriterionKey(r.ID, i), Requirement: r.Code, Command: strings.TrimSpace(ac.Verify),
			})
		}
	}
	rec.Digest = verifyDigest(rec.Commands)
	return e.putRecord(ctx, verifyFreezeAggregate, initiativeID, verifyFreezeEvent, rec.Digest, rec)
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
	frozen, _, err := e.frozenVerifyCommands(ctx, cs.InitiativeID)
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
			if fz, ok := frozen[key]; ok {
				entry.Command, entry.Frozen = fz.Command, true
				if live != fz.Command {
					advisories = append(advisories, e.verifyChangedFinding(cs, entry, live))
				}
			} else if live != "" {
				entry.Command = live
			} else {
				continue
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
func (e *Engine) runVerifyChecks(ctx context.Context, cs *domain.ChangeSet, workRoot string) ([]domain.Finding, bool, map[string]string) {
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
		}}, true, nil
	}
	findings := append([]domain.Finding(nil), advisories...)
	raw := map[string]string{}
	blocked := false
	if len(entries) > 0 {
		if why := e.verifyImageMissing(); why != "" {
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
			}), false, raw
		}
	}
	results := make([]verifyResult, 0, len(entries))
	for _, v := range entries {
		var rc checkRaw
		desc := fmt.Sprintf("acceptance criterion %s verify passes", v.label())
		f := e.checkCommand(ctx, cs, workRoot, "acceptance", "check.image", desc, v.Command, detectedCommand{}, &rc)
		header := "criterion: " + v.Key + "\nrequirement: " + v.label() + "\ncommand: " + e.redactEvidence(v.Command) + "\n"
		if rc.Ran {
			exitLine := fmt.Sprintf("exit code %d", rc.ExitCode)
			if strings.Contains(f.Evidence, "timed out after") {
				for _, l := range strings.Split(f.Evidence, "\n") {
					if strings.HasPrefix(l, "timed out after ") {
						exitLine = l
						break
					}
				}
			}
			f.Evidence = header + rc.Prefix + exitLine + "\n" + e.redactEvidence(lastLines(rc.Output, verifyTailLines))
			raw["acceptance:"+v.Key] = rc.Output
		} else {
			f.Evidence = header + f.Evidence
		}
		if f.Severity.Blocking() {
			blocked = true
			f.Recommendation = "make the criterion's verify command exit 0 (it runs in the check sandbox with no network), or fix the code it checks, and re-execute"
		}
		findings = append(findings, f)
		results = append(results, verifyResult{
			Key: v.Key, Requirement: v.Requirement, Command: v.Command, Frozen: v.Frozen,
			Ran: rc.Ran, ExitCode: rc.ExitCode,
			Passed: rc.Ran && rc.ExitCode == 0 && !f.Severity.Blocking(),
			Tail:   e.redactEvidence(lastLines(rc.Output, verifyTailLines)),
		})
	}
	if len(results) > 0 {
		rec := verifyResultRecord{ChangeSetID: cs.ID, Results: results}
		if err := e.putRecord(ctx, verifyResultAggregate, cs.ID, verifyResultEvent, cs.HumanID, rec); err != nil {
			// Not fatal: without the record a passing verify is simply not turned
			// into evidence, and the criterion stays needs_manual.
			e.log.Warn("could not record verify results", "change_set", cs.HumanID, "error", err)
		}
	}
	return findings, blocked, raw
}

// verifyImageMissing returns why the check sandbox has no image to run verify
// commands in ("" when it has one): the same two sources checkCommand reads,
// check.image and the image derived from the project's toolchain markers.
func (e *Engine) verifyImageMissing() string {
	if e.cfg.Check.Image != "" {
		return ""
	}
	derived, evidence := detectToolchainImage(e.workspaceRoot)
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
	return fmt.Sprintf("%s → exit %d: %s", e.redactEvidence(r.Command), r.ExitCode, e.redactEvidence(lastLines(r.Tail, verifyTailLines)))
}
