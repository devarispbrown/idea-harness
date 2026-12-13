// Judgment copy that branches on judgment_reason or status (D2), extracted
// as pure functions so the wording rules are unit-testable without a DOM.

// showsRevisePrd reports whether Define's "Revise PRD to vN →" action belongs
// on screen. All four judgment reasons (prd_review, plan_dependencies,
// plan_review, verification) share the same `needs_human_judgment` status, so
// status alone cannot tell a stalled PRD review from a stalled plan review;
// only the reason can.
//
// H3: this used to also treat undefined/"" as prd_review, on the theory that
// it was legacy data predating judgment_reason. In practice App.tsx was
// simply never threading `judgment_reason` through to this page at all, so
// EVERY park -- including a plan-review or plan-dependencies park -- arrived
// here as undefined and showed "Revise PRD", a wrong and destructive-looking
// action on a PRD that was not actually what was parked. Now that the reason
// is wired through, an absent reason fails closed: only an explicit
// "prd_review" shows the action, so a bug that drops the reason again hides
// the button instead of mis-showing it.
export function showsRevisePrd(reason: string | undefined): boolean {
  return reason === "prd_review";
}

// openItemsNote is the text under Define's "N things need your judgment"
// heading. Once the PRD is already approved, unresolved items (an unanswered
// question, say) are optional cleanup, not a blocker — restating "this will
// revise the PRD" there contradicts the APPROVED pill shown next to it.
//
// Only a PRD actually waiting on review revises. Checking status === "approved"
// alone kept promising a PRD revision on every later status -- plan approved,
// complete -- while the CLI said nothing was waiting.
//
// At prd_gate the PRD is approved as it stands, so nothing revises; and a
// question flagged [NEEDS CLARIFICATION] is not optional -- the approve is
// refused while one is open -- and questions carry no recommendation.
export function openItemsNote(status: string, nextVersion: number, judgmentReason?: string, clarifications = 0): string {
  if (status === "needs_human_judgment" && judgmentReason === "prd_gate") {
    return clarifications > 0
      ? "Answer the questions marked [NEEDS CLARIFICATION] before you approve"
      : "Answer what you can, then approve the PRD";
  }
  return status === "needs_human_judgment" && judgmentReason === "prd_review"
    ? `then the PRD revises to v${nextVersion} and Design unlocks`
    : "Optional: a decision you leave open uses its recommendation; questions have none";
}

// reviseExplanation is the commit-bar line next to "Revise PRD". Only a
// decision carries a recommendation (a question has none), so the count of
// items that "use the recommendation" is the decisions that have one -- the
// old "N unresolved will use the recommendation" counted questions and
// findings too and contradicted the "questions carry no recommendation" note.
export function reviseExplanation(withRecommendation: number, openCount: number): string {
  if (openCount === 0) return "All resolved — regenerate the PRD.";
  if (withRecommendation === 0) return `${openCount} open; none has a recommendation, so the revision uses what you have answered.`;
  const rest = openCount - withRecommendation;
  return `${withRecommendation} unanswered decision${withRecommendation === 1 ? "" : "s"} will use ${withRecommendation === 1 ? "its" : "their"} recommendation` +
    (rest > 0 ? `; ${rest} other${rest === 1 ? "" : "s"} ha${rest === 1 ? "s" : "ve"} none.` : ".");
}

// planTaskActions says which task controls Plan offers. Once the plan is
// approved it is what Build runs, so only cancelling a task remains; once the
// initiative is complete, nothing. The controls used to stay and fail with an
// unhandled 409.
//
// Wave 3 extends this with merge, split and dependsOn (review B3's plan
// editing: merge/split tasks, edit dependencies) -- each behaves exactly like
// `reorder`, available only before the plan is approved, since all four
// reshape the very structure Build then executes against.
export interface PlanTaskActions {
  reorder: boolean;
  edit: boolean;
  cancel: boolean;
  add: boolean;
  merge: boolean;
  split: boolean;
  dependsOn: boolean;
}
export function planTaskActions(status: string): PlanTaskActions {
  if (status === "complete") {
    return { reorder: false, edit: false, cancel: false, add: false, merge: false, split: false, dependsOn: false };
  }
  if (status === "plan_approved") {
    return { reorder: false, edit: false, cancel: true, add: false, merge: false, split: false, dependsOn: false };
  }
  return { reorder: true, edit: true, cancel: true, add: true, merge: true, split: true, dependsOn: true };
}

// PLAN_LOCKED_STATUSES are every status reachable only once a plan has been
// approved. Once approved it is the fixed input Build executes against;
// editing a task there would silently rewrite what was approved without
// another review cycle. This used to check only "plan_approved", so a
// completed initiative -- unambiguously post-approval -- still showed live
// Edit/Delete controls on a plan that had already been executed.
const PLAN_LOCKED_STATUSES = new Set(["plan_approved", "complete"]);

// planTaskEditable reports whether a plan task's Edit/Delete controls should
// render.
export function planTaskEditable(status: string): boolean {
  return !PLAN_LOCKED_STATUSES.has(status);
}
