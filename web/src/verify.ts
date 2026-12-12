// Shared, pure Verify-phase decision logic. App.tsx's sidebar rail and
// VerifyPage's own header used to compute the "requirements verified" count
// independently -- App.tsx hard-coded it to 0 ("wired in the Verify page,
// step 9") and never actually wired it, so the sidebar read "0 requirements
// verified" while the page itself correctly showed "1 of 1" (K). Both now
// call this function on the same requirements list.

export interface RequirementStatus {
  status: string;
}

// Mirrors VerifyPage's own definition of "verified": active (not removed)
// requirements whose status is "verified". Waived requirements are out of
// scope for the count, same as the page's denominator.
export function verifiedRequirementCount(reqs: RequirementStatus[]): number {
  return reqs.filter((r) => r.status !== "removed" && r.status === "verified").length;
}

export interface ChangeSetStatus {
  status: string;
  // no_op (H8 fix): true when the change set touched zero files
  // (domain.ChangeSet.NoOp). An applied no_op change set is not "something
  // built" -- the backend's own confirm_passing_tests gate agrees
  // (runtime.go's confirmPassingTests skips straight to "no applied change
  // set yet" unless at least one change set ImplementsTask(), i.e. applied
  // AND !NoOp). Before this field existed here, `hasBuiltSomething` counted
  // ANY applied change set, so an initiative whose only applied change set
  // was a no-op showed Pass/Fail enabled and offered "Confirm all with
  // passing tests" -- a button the backend then refused for every single
  // requirement.
  no_op?: boolean;
}

// Verify's Pass/Fail only mean something once a change set has actually
// landed in the workspace -- otherwise "pass" would be recording evidence
// against code that was never applied. A no_op applied change set touched
// nothing, so it does not count either (H8 fix, see ChangeSetStatus.no_op).
export function hasBuiltSomething(changeSets: ChangeSetStatus[]): boolean {
  return changeSets.some((c) => c.status === "applied" && !c.no_op);
}

// stripSourceTag removes a leading "[...]" attribution prefix -- e.g.
// "[Source: human_approved task]" -- that the model prepends when
// re-listing a requirement across revise cycles. internal/workflow/dedup.go's
// normalizeJudgment strips the same prefix, but only for COMPARISON
// (dedup), lower-casing and stripping punctuation along the way; the stored
// text itself keeps the tag, so it showed up verbatim in VerifyPage's
// requirement statement. This is the display-only equivalent: it strips
// every leading bracketed tag but leaves the rest of the text exactly as
// written, casing and punctuation included.
export function stripSourceTag(text: string): string {
  let s = text.trimStart();
  while (s.startsWith("[")) {
    const end = s.indexOf("]");
    if (end < 0) break;
    s = s.slice(end + 1).trimStart();
  }
  return s;
}

// stripSourceTagsInText removes "[Source: ...]" attributions wherever they
// appear in a document, for display. stripSourceTag handles a single leading
// tag on a requirement title; the PRD reader shows whole documents, where the
// tags sit at the start of list items. Only tags starting "[Source:" are
// touched, so ordinary bracketed text survives.
export function stripSourceTagsInText(text: string): string {
  return text.replace(/\[Source:[^\]\n]*\]\s*/gi, "");
}

// ---- task 7: evidence from tests (C2 wire contract) ----------------------
//
// A requirement's `evidence_tests` (docs/plans/icp-v06.md "C2 wire
// contract"): the test names a passing check maps to, so a passing check
// reads as evidence rather than a human having to re-derive it.

export interface EvidenceTest {
  name: string;
  status: "passed" | "failed";
  change_set?: string;
}

// allEvidencePassed is true only when there IS evidence and every one of it
// passed -- an empty list is "no automatic evidence", not "all passed",
// which matters for hasConfirmableEvidence below (an empty list must never
// make a requirement look confirmable).
export function allEvidencePassed(tests: EvidenceTest[] | undefined): boolean {
  return !!tests && tests.length > 0 && tests.every((t) => t.status === "passed");
}

// evidenceSummary (task 7's exact wording) is the line shown per requirement:
// "✓ 3 passing tests: test_a, test_b, test_c" when every mapped test passed,
// or a plainer count when some failed -- criteria with no passing evidence at
// all keep the manual Pass/Fail with nothing extra to show here.
export function evidenceSummary(tests: EvidenceTest[] | undefined): string {
  if (!tests || tests.length === 0) return "";
  const names = tests.map((t) => t.name);
  if (allEvidencePassed(tests)) {
    return `✓ ${tests.length} passing test${tests.length === 1 ? "" : "s"}: ${names.join(", ")}`;
  }
  const passed = tests.filter((t) => t.status === "passed").length;
  return `${passed} of ${tests.length} tests passing: ${names.join(", ")}`;
}

export interface EvidenceRequirementLike {
  status: string;
  evidence_tests?: EvidenceTest[];
}

// isConfirmCandidate mirrors the backend's own confirm_passing_tests
// eligibility rule exactly (C3/H1/H4, review fix): only an `approved`
// requirement whose mapped tests all passed. Not `draft`/`removed` (never
// awaiting a sign-off), and never `verified`/`failed`/`waived` -- those are
// a decision already made, human or otherwise, that confirm must not
// silently overwrite.
function isConfirmCandidate(r: EvidenceRequirementLike): boolean {
  return r.status === "approved" && allEvidencePassed(r.evidence_tests);
}

// hasConfirmableEvidence gates the "Confirm all with passing tests" button
// (task 7): it only makes sense to offer when at least one requirement is
// actually eligible -- otherwise the button would post
// `confirm_passing_tests` and confirm nothing.
export function hasConfirmableEvidence(reqs: EvidenceRequirementLike[]): boolean {
  return reqs.some(isConfirmCandidate);
}

// confirmableRequirementCodes lists exactly which requirement codes a
// confirm_passing_tests call would flip right now (H1, review fix): shown in
// the confirm dialog before the human commits to it, rather than a bare
// "are you sure?" naming nothing.
export function confirmableRequirementCodes(reqs: (EvidenceRequirementLike & { code: string })[]): string[] {
  return reqs.filter(isConfirmCandidate).map((r) => r.code);
}

// ---- autopilot evidence (M10 S5, AC-15) ------------------------------------
//
// With autopilot on, Verify is read-only: every criterion shows pass or fail
// with the evidence that decided it (the command, its exit code and the tail of
// its output), or, for a manual criterion, why no command can decide it. Pass,
// Fail and Waive come back only for a requirement with a manual criterion still
// open.

// CriterionEvidence is one criterion's most recent command run. The server
// does not send it on every daemon, so every field is optional and the view
// falls back to the criterion's own `verify` command.
export interface CriterionEvidence {
  command?: string;
  exit_code?: number;
  passed?: boolean;
  tail?: string;
}

export interface AutopilotCriterionInput {
  metric: string;
  target: string;
  condition: string;
  verify?: string;
  verify_kind?: string;
  manual_reason?: string;
  evidence?: CriterionEvidence | null;
  // The newest evidence is needs_manual: nobody has checked it yet.
  awaiting_person?: boolean;
}

export type CriterionState = "pass" | "fail" | "manual" | "pending";

export interface CriterionView {
  state: CriterionState;
  label: string;
  command: string;
  exitCode: number | null;
  tail: string;
  // Why a manual criterion needs a person.
  manualReason: string;
  // True for a manual criterion nothing has passed yet: the only case where
  // Pass and Fail show under autopilot.
  openManual: boolean;
}

// criterionView decides one criterion's state. A verified requirement passes
// all of its criteria (how the page already counts them). Recorded evidence
// decides the rest. A manual criterion stays open until its requirement is
// verified or waived. Anything else has not run yet.
export function criterionView(c: AutopilotCriterionInput, requirementStatus: string): CriterionView {
  const ev = c.evidence ?? null;
  const command = ev?.command || c.verify || "";
  const exitCode = typeof ev?.exit_code === "number" ? ev.exit_code : null;
  const base = { command, exitCode, tail: ev?.tail ?? "", manualReason: c.manual_reason ?? "", openManual: false };
  // Before the requirement's status: autopilot verifies a requirement whose
  // manual criteria still wait on a person, and those read "Passed" here
  // while the Inbox, the run report and Gaps said "needs you" (UX pass
  // 2026-12).
  if (c.awaiting_person && requirementStatus !== "waived") {
    return { ...base, state: "manual", label: "Needs you", openManual: true };
  }
  if (requirementStatus === "verified") return { ...base, state: "pass", label: "Passed" };
  if (ev && ev.passed === false) return { ...base, state: "fail", label: "Failed" };
  if (ev && ev.passed === true) return { ...base, state: "pass", label: "Passed" };
  if (c.verify_kind === "manual") {
    return { ...base, state: "manual", label: "Needs you", openManual: requirementStatus !== "waived" };
  }
  if (requirementStatus === "failed") return { ...base, state: "fail", label: "Failed" };
  return { ...base, state: "pending", label: "Not run yet" };
}

// evidenceLine is the one-line "command (exit N)" shown above the output tail.
export function evidenceLine(v: Pick<CriterionView, "command" | "exitCode">): string {
  if (!v.command) return "";
  return v.exitCode === null ? v.command : `${v.command} (exit ${v.exitCode})`;
}

// requirementActionable: with autopilot off, always. With it on, Pass, Fail
// and Waive show only for a requirement that still has an open manual
// criterion.
export function requirementActionable(autopilot: boolean, views: CriterionView[]): boolean {
  if (!autopilot) return true;
  return views.some((v) => v.openManual);
}
