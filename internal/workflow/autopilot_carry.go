package workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

// Fix rounds build forward (real-model run 6). A change set autopilot sends
// back is rejected and never applied, and the next round's work root is a
// fresh copy of the workspace, so each round started from scratch: a fix made
// in round 2 was lost in round 3, and round 3's brief named only round 2's
// findings, so nothing said to keep it. Under autopilot the next round now
// starts from the previous attempt's files, and its brief also lists the
// findings of the earlier rounds.

// priorAttemptToCarry returns the change set whose files the next round of
// a task starts from: under autopilot, the task's newest change set when
// autopilot sent it back (rejected, not empty) and nothing on it is a hard
// stop. A hard stop (a credential, a path escape) is never carried forward,
// even into a round a person gave after resolving it.
func (e *Engine) priorAttemptToCarry(ctx context.Context, prior []domain.ChangeSet) (domain.ChangeSet, bool) {
	if !e.snapshotConfig().cfg.Autopilot.Enabled {
		return domain.ChangeSet{}, false
	}
	latest, ok := newestChangeSet(prior)
	if !ok || latest.Status != domain.ChangeSetRejected || latest.NoOp || latest.PatchDigest == "" {
		return domain.ChangeSet{}, false
	}
	findings, err := e.db.ListFindingsByTarget(ctx, "change_set", latest.ID)
	if err != nil {
		return domain.ChangeSet{}, false
	}
	for _, f := range findings {
		if f.Disposition == domain.DispositionNotASecret {
			continue
		}
		if apHardStops[f.Code] || f.Category == "secret_sweep" || f.SecretFingerprint != "" {
			return domain.ChangeSet{}, false
		}
	}
	// Autopilot, not a person, sent it back: its journal has a fix-round or
	// park result for this change set (apSendBack runs for both).
	entries, err := e.apJournal(ctx, latest.InitiativeID)
	if err != nil {
		return domain.ChangeSet{}, false
	}
	for _, en := range entries {
		if en.Type == apEvResult && en.Rec.ChangeSet == latest.HumanID && en.Rec.TaskID == latest.TaskID &&
			(en.Rec.Outcome == apOutcomeFix || en.Rec.Outcome == apOutcomeParked) {
			return latest, true
		}
	}
	return domain.ChangeSet{}, false
}

// carryPriorAttempt writes the previous attempt's files into a freshly seeded
// work root, after the before snapshot, so they are part of this round's diff
// against the workspace: the new change set is the whole change, reviewed and
// checked as one. A file whose base changed since is not carried.
func (e *Engine) carryPriorAttempt(workRoot string, cs domain.ChangeSet) *carryResult {
	patch, err := e.loadPatch(&cs)
	if err != nil {
		if e.log != nil {
			e.log.Warn("could not load the previous attempt to carry forward", "change_set", cs.HumanID, "error", err)
		}
		return nil
	}
	res := &carryResult{digests: map[string]string{}, from: cs.HumanID}
	e.writeCarried(workRoot, patch.Files, res)
	if e.log != nil {
		e.log.Info("carried the previous attempt into this round", "change_set", cs.HumanID,
			"carried", len(res.carried), "skipped", len(res.skipped))
	}
	return res
}

// carryBriefNote tells the implementer where its work root starts, from what
// was actually carried; "" when nothing was.
func carryBriefNote(res *carryResult) string {
	if res == nil || res.from == "" || len(res.carried) == 0 {
		return ""
	}
	note := fmt.Sprintf("Your work root already contains your previous attempt (%s), not a fresh copy of the workspace. "+
		"Keep what it got right, including fixes for the findings of earlier rounds, and change only what the results "+
		"below say is still wrong.", res.from)
	if len(res.skipped) > 0 {
		note += " These files of that attempt were not carried, because the workspace changed there since; " +
			"redo what they need: " + strings.Join(res.skipped, "; ")
	}
	return note
}

// earlierRoundsSection lists the blocking findings of the task's change sets
// before the newest one: what earlier rounds were sent back for, so a fix is
// not undone. Each finding once, by its no-progress identity, newest first.
func (e *Engine) earlierRoundsSection(ctx context.Context, prior []domain.ChangeSet, latest domain.ChangeSet) string {
	var older []domain.ChangeSet
	for _, cs := range prior {
		if cs.ID != latest.ID && cs.Status == domain.ChangeSetRejected {
			older = append(older, cs)
		}
	}
	if len(older) == 0 {
		return ""
	}
	// newest first
	for i := 0; i < len(older); i++ {
		for j := i + 1; j < len(older); j++ {
			if older[j].CreatedAt.After(older[i].CreatedAt) {
				older[i], older[j] = older[j], older[i]
			}
		}
	}
	seen := map[string]bool{}
	var lines []string
	for _, cs := range older {
		findings, err := e.db.ListFindingsByTarget(ctx, "change_set", cs.ID)
		if err != nil {
			continue
		}
		for _, f := range findings {
			// Closed by autopilot when it sent the change set back: still a
			// reason. Dismissed by a person: not one.
			sentBack := f.Disposition == domain.DispositionRejected && f.DispositionActor == store.ActorAutopilot
			if f.Advisory || !f.Severity.Blocking() || (f.ResolvesBlocking() && !sentBack) {
				continue
			}
			if f.Code == domain.DenyCodeSecretSweep || f.SecretFingerprint != "" {
				continue
			}
			id := findingIdentity(f)
			if seen[id] {
				continue
			}
			seen[id] = true
			line := fmt.Sprintf("- %s (%s): %s", f.Category, cs.HumanID, e.redact(oneLine(f.Finding, apLineMax)))
			if f.Category == "build" || f.Category == "tests" {
				line = fmt.Sprintf("- %s failed (%s)", f.Category, cs.HumanID)
			}
			lines = append(lines, line)
			if len(lines) >= 10 {
				break
			}
		}
		if len(lines) >= 10 {
			break
		}
	}
	if len(lines) == 0 {
		return ""
	}
	// Bounded (10 lines of at most apLineMax runes), so it sits outside apBriefMax.
	return "\nEarlier rounds of this task were also sent back for these; keep them fixed:\n" + strings.Join(lines, "\n") + "\n"
}
