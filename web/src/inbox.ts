// Pure Inbox logic (M10 S5, AC-14): ordering, labels and counts for
// GET .../inbox. The Inbox absorbs the old Needs-you queue: one list of every
// open human item, each with the actions the server says resolve it.
import type { InboxItem, InboxKind } from "./autopilotApi";

export const INBOX_EMPTY = "Nothing needs you.";

const KIND_LABEL: Record<InboxKind, string> = {
  approval: "Approval",
  release: "Release",
  failed: "Failed run",
  budget: "Spending cap",
  verification: "Failed requirement",
  parked_task: "Parked task",
  change_set: "Change set",
  finding: "Finding",
  decision: "Decision",
  question: "Question",
  manual_criterion: "Manual criterion",
};

// kindLabel names an item's kind. A kind this client does not know yet still
// renders, title-cased, rather than vanishing (the same rule queue.ts keeps).
export function kindLabel(kind: string): string {
  const known = (KIND_LABEL as Record<string, string>)[kind];
  if (known) return known;
  if (!kind) return "Item";
  return kind.charAt(0).toUpperCase() + kind.slice(1).replace(/_/g, " ");
}

// What blocks the most work comes first: a release waiting to merge, then a
// parked task, then the rest. Unknown kinds sort last.
// A gate's approval holds the whole run, so it leads.
const KIND_ORDER: string[] = ["approval", "release", "failed", "budget", "verification", "parked_task", "change_set", "finding", "decision", "question", "manual_criterion"];

function rank(kind: string): number {
  const i = KIND_ORDER.indexOf(kind);
  return i === -1 ? KIND_ORDER.length : i;
}

// sortInbox orders by kind, then oldest first (the longest-waiting item leads),
// and keeps the server's order for ties. It never drops an item.
export function sortInbox(items: InboxItem[]): InboxItem[] {
  return items
    .map((item, index) => ({ item, index }))
    .sort((a, b) => {
      const byKind = rank(a.item.kind) - rank(b.item.kind);
      if (byKind !== 0) return byKind;
      const ta = Date.parse(a.item.created_at) || 0;
      const tb = Date.parse(b.item.created_at) || 0;
      return ta - tb || a.index - b.index;
    })
    .map(({ item }) => item);
}

// inboxCountText is the link text on the Now/Needs-you strip.
export function inboxCountText(n: number): string {
  return n === 1 ? "1 item needs you" : `${n} items need you`;
}

// itemActions is an item's actions, never null.
export function itemActions(item: InboxItem): NonNullable<InboxItem["actions"]> {
  return item.actions ?? [];
}

// itemHint is a one-line fix for a parked task whose only action ("Give it one
// more round") cannot help on its own. It is only for a hard stop whose reason
// says a check could not run on the host (`host_exec on CHG-n: ...`: no sandbox
// image, Docker unavailable): a setup problem, not the code's, so another round
// fails the same way. The daemon's own text already carries a "Fix:" when the
// finding had a recommendation; the hint is not added on top of that.
export function itemHint(item: InboxItem): string {
  if (item.kind !== "parked_task" || item.reason !== "hard_stop") return "";
  const detail = item.detail ?? "";
  if (!/^(\S+: )?host_exec on /.test(detail) || /\bFix:/.test(detail)) return "";
  return "This is a setup problem, not the code: the checks cannot run. Pin check.image in harness.yaml to a toolchain image (for example golang:1.25 or node:22) and make sure Docker is running, then give it one more round.";
}
