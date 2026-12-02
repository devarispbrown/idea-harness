import { useState } from "react";
import LineageChip from "./LineageChip";
import InlinePanel from "./InlinePanel";
import { isSubmitShortcut } from "./shortcuts";
import { denyExplanation } from "./denyCodes";

export interface DecisionItem {
  id: string;
  code: string;
  question: string;
  recommendation: string;
  options: string[];
  status: string;
  resolution?: string;
  // "product" | "architecture" | "design" | "security" | "operations" (§19).
  // Only "product" decisions are PRD decisions; the rest are raised during
  // Design and are scoped there, not onto Define (D1/judgmentScope.ts).
  type?: string;
}
export interface FindingItem {
  id: string;
  severity: string;
  finding: string;
  recommendation: string;
  disposition?: string;
  // What the review that produced this finding looked at: "prd" or
  // "requirement" for the PRD review, "execution_plan" for the plan review
  // (older rows may still carry "" or "initiative" -- see judgmentScope.ts),
  // "task" for a plan-scoped task finding, "change_set" for Build's per-task
  // review. Used to scope findings to the right phase (D1/judgmentScope.ts).
  target_type?: string;
  // Set on the deterministic plan-stage checks (traceability, dependency
  // cycle, unresolved dependency) regardless of what target_type their row
  // happens to carry -- C2: this is the second, independent way a finding is
  // recognized as Plan's, since older rows' target_type alone is ambiguous.
  review_run_id?: string;
  // The machine-readable system-deny code (domain.DenyCode), when this finding
  // is a deterministic system refusal (secret_sweep, blast_radius, …) rather
  // than a model's review finding. Empty for model findings.
  code?: string;
}
export interface QuestionItem {
  id: string;
  question: string;
  status: string;
  // The answer's text, served by the questions list once answered.
  answer?: string;
  answered_by?: string;
  // Flagged [NEEDS CLARIFICATION]: while one is open the PRD cannot be approved.
  needs_clarification?: boolean;
}

export const DISPOSITIONS: { value: string; label: string }[] = [
  { value: "mitigate", label: "Fix it" },
  { value: "accepted_risk", label: "Accept risk" },
  { value: "not_applicable", label: "Not applicable" },
  { value: "deferred", label: "Defer" },
  { value: "fixed", label: "Fixed" },
  { value: "duplicate", label: "Duplicate" },
  { value: "rejected", label: "Rejected" },
];
const DISPOSITIONS_VISIBLE = DISPOSITIONS.slice(0, 4);
const DISPOSITIONS_OVERFLOW = DISPOSITIONS.slice(4);

function severityClass(sev: string): string {
  switch (sev) {
    case "critical":
    case "high":
      return "chip-failing";
    case "medium":
      return "chip-needs-you";
    default:
      return "chip-inactive";
  }
}

function IdChip({ label, className }: { label: string; className: string }) {
  return <span className={`idchip ${className}`}>{label}</span>;
}

export function DecisionCard({
  d,
  onResolve,
  onReopen,
  projectId,
  initiativeId,
  // typeLabel (M6): Define now shows every decision type, not just PRD
  // ("product") ones, so each card needs to say which stage raised it —
  // without this an architecture/design/security/operations decision reads
  // as if it were a PRD decision.
  typeLabel,
}: {
  d: DecisionItem;
  onResolve: (resolution: string) => void;
  onReopen: () => void;
  projectId: string;
  initiativeId: string;
  typeLabel?: string;
}) {
  const [writing, setWriting] = useState(false);
  const [custom, setCustom] = useState("");
  if (d.status !== "open") {
    return (
      <section className="judgment-card resolved">
        <div className="jc-head">
          <LineageChip label={d.code} className="chip-accent" projectId={projectId} initiativeId={initiativeId} nodeType="decision" nodeId={d.id} />
          {typeLabel && <IdChip label={typeLabel} className="chip-inactive" />}
          <span className="jc-title">{d.question}</span>
        </div>
        <p className="jc-resolution">
          Resolved: <strong>{d.resolution || "(no resolution)"}</strong>
        </p>
        <button className="jc-ghost" onClick={onReopen}>
          Undo
        </button>
      </section>
    );
  }
  const others = (d.options ?? []).filter((o) => o !== d.recommendation);
  return (
    <section className="judgment-card">
      <div className="jc-head">
        <LineageChip label={d.code} className="chip-accent" projectId={projectId} initiativeId={initiativeId} nodeType="decision" nodeId={d.id} />
        {typeLabel && <IdChip label={typeLabel} className="chip-inactive" />}
        <span className="jc-title">{d.question}</span>
      </div>
      {d.recommendation && (
        <p className="jc-rec">
          Recommendation: <strong>{d.recommendation}</strong>
        </p>
      )}
      <div className="jc-actions">
        {d.recommendation && (
          <button className="jc-primary" onClick={() => onResolve(d.recommendation)}>
            ✓ {d.recommendation}
          </button>
        )}
        {others.map((o) => (
          <button key={o} className="jc-secondary" onClick={() => onResolve(o)}>
            {o}
          </button>
        ))}
        <button className="jc-secondary" aria-expanded={writing} onClick={() => setWriting((v) => !v)}>
          Write my own…
        </button>
      </div>
      {writing && (
        // A disclosure: focus moves to the field, Escape closes it and puts
        // focus back on "Write my own…". Enter (or ⌘/Ctrl+Enter, as in every
        // note field) resolves with what was typed.
        <InlinePanel className="jc-own" label={`Your own resolution for ${d.code}`} onClose={() => setWriting(false)}>
          <input
            className="text-input"
            placeholder="Your resolution…"
            aria-label={`Your resolution for ${d.code}: ${d.question}`}
            value={custom}
            onChange={(e) => setCustom(e.target.value)}
            onKeyDown={(e) => {
              if ((e.key === "Enter" || isSubmitShortcut(e.nativeEvent)) && custom.trim()) {
                e.preventDefault();
                onResolve(custom.trim());
              }
            }}
          />
          <button
            className="jc-primary"
            onClick={() => custom.trim() && onResolve(custom.trim())}
          >
            Resolve
          </button>
        </InlinePanel>
      )}
    </section>
  );
}

export function FindingCard({
  f,
  onDisposition,
}: {
  f: FindingItem;
  onDisposition: (disposition: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const deny = denyExplanation(f.code);
  if (f.disposition) {
    const label = DISPOSITIONS.find((d) => d.value === f.disposition)?.label ?? f.disposition;
    return (
      <section className="judgment-card resolved">
        <div className="jc-head">
          <IdChip label={f.severity.toUpperCase()} className={severityClass(f.severity)} />
          <span className="jc-title">{f.finding}</span>
        </div>
        <p className="jc-resolution">
          <span className="jc-disp">{label}</span>
        </p>
      </section>
    );
  }
  return (
    <section className={`judgment-card${deny ? " jc-system-deny" : ""}`}>
      <div className="jc-head">
        <IdChip label={f.severity.toUpperCase()} className={severityClass(f.severity)} />
        {deny && <IdChip label="SYSTEM DENY" className="chip-failing" />}
        <span className="jc-title">{f.finding}</span>
      </div>
      {deny && (
        // P0.3: a system deny renders as what / why / next, one line by
        // default, expandable — never a raw "system deny <code>" string.
        <details className="jc-deny">
          <summary className="jc-deny-summary">{deny.label}</summary>
          <div className="jc-deny-body">
            <p>
              <strong>What:</strong> {deny.what}
            </p>
            <p>
              <strong>Why:</strong> {deny.why}
            </p>
            <p>
              <strong>Next:</strong> {deny.next}
            </p>
            {deny.command && <code className="nn-command">{deny.command}</code>}
          </div>
        </details>
      )}
      {f.recommendation && (
        <p className="jc-rec">
          Recommendation: <strong>{f.recommendation}</strong>
        </p>
      )}
      <div className="jc-actions">
        {DISPOSITIONS_VISIBLE.map((d) => (
          <button
            key={d.value}
            className={d.value === "mitigate" ? "jc-primary" : "jc-secondary"}
            onClick={() => onDisposition(d.value)}
          >
            {d.label}
          </button>
        ))}
        <button
          className="jc-secondary"
          aria-expanded={open}
          aria-label="More dispositions"
          onClick={() => setOpen((v) => !v)}
        >
          …
        </button>
        {open && (
          <span className="jc-overflow">
            {DISPOSITIONS_OVERFLOW.map((d) => (
              <button key={d.value} className="jc-secondary" onClick={() => onDisposition(d.value)}>
                {d.label}
              </button>
            ))}
          </span>
        )}
      </div>
    </section>
  );
}

export function QuestionCard({
  q,
  suggested,
  onAnswer,
  onSuggest,
}: {
  q: QuestionItem;
  suggested?: string;
  onAnswer: (answer: string) => void;
  onSuggest: () => void;
}) {
  const [answer, setAnswer] = useState("");
  if (q.status !== "open") {
    // Answered questions render here, read-only, for Define's Resolved
    // section. This used to return null, so a question vanished the moment
    // it was answered, along with the answer itself.
    return (
      <section className="judgment-card resolved">
        <div className="jc-head">
          <IdChip label={`Q-${q.id.slice(0, 6).toUpperCase()}`} className="chip-inactive" />
          <span className="jc-title">{q.question}</span>
          <span className="phase-pill pill-verified">answered</span>
        </div>
        <div className="jc-answer">
          {q.answer ? <>Answer: <strong>{q.answer}</strong></> : "Answered."}
          {q.answered_by && <span className="muted"> · by {q.answered_by}</span>}
        </div>
      </section>
    );
  }
  return (
    <section className="judgment-card">
      <div className="jc-head">
        <IdChip label={`Q-${q.id.slice(0, 6).toUpperCase()}`} className="chip-inactive" />
        <span className="jc-title">{q.question}</span>
      </div>
      {suggested && !answer.trim() && (
        <div className="jc-suggested">
          Suggested: <strong>{suggested}</strong>
          <button className="jc-ghost" onClick={() => setAnswer(suggested)}>
            Use
          </button>
        </div>
      )}
      <div className="jc-ask">
        <input
          className="text-input"
          aria-label={`Answer to: ${q.question}`}
          placeholder="Your answer…"
          value={answer}
          onChange={(e) => setAnswer(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && answer.trim()) onAnswer(answer.trim());
          }}
        />
        <button className="jc-secondary" onClick={onSuggest}>
          ✨ Suggest
        </button>
        {answer.trim() && (
          <button className="jc-primary" onClick={() => onAnswer(answer.trim())}>
            Answer
          </button>
        )}
      </div>
    </section>
  );
}
