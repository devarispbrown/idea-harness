import { useEffect, useRef, useState } from "react";
import { announce } from "./announce";
import {
  inboxActionError,
  needsAnswer,
  runInboxAction,
  withAnswer,
  type InboxAction,
  type InboxItem,
} from "./autopilotApi";
import { errMessage } from "./buildLogic";
import PhaseHeader from "./PhaseHeader";
import { INBOX_EMPTY, itemActions, itemHint, kindLabel, sortInbox } from "./inbox";
import { phaseHref } from "./router";
import type { InboxState } from "./useAutopilotData";

// where an item's own page is: the release review, Build for a parked task,
// Verify for a manual criterion, Define for the judgments.
function itemHref(item: InboxItem): string {
  const id = item.initiative_id;
  if (!id) return "";
  switch (item.kind) {
    case "release":
      return `#/i/${id}/release`;
    case "change_set":
      return phaseHref(id, "build");
    case "parked_task":
      return phaseHref(id, "build");
    case "manual_criterion":
    case "verification":
      return phaseHref(id, "verify");
    case "approval":
      return phaseHref(id, item.reason === "plan_gate" ? "plan" : "define");
    default:
      return phaseHref(id, "define");
  }
}

// InboxPage is the one page with every open human item (AC-14): decisions,
// questions, blocking findings, parked tasks with the reason they stopped,
// manual criteria and a release awaiting approval. It absorbs the old
// cross-initiative Needs-you queue (`#/queue` redirects here). Each item says
// what it is, why, and carries the buttons the server offers to resolve it.
//
// It does not fetch: the shell reads the inbox once (useAutopilotData) and
// hands it down, and `onReload` refetches it after an action.
export default function InboxPage({
  projectId,
  initiativeId,
  inbox,
  onReload,
}: {
  projectId: string;
  // When set, only that initiative's items (`#/i/:id/inbox`).
  initiativeId?: string;
  inbox: InboxState;
  onReload: () => Promise<void>;
}) {
  const [busy, setBusy] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  // Typed answers for an action whose body has an "<answer>" placeholder.
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const rootRef = useRef<HTMLDivElement>(null);

  const all = inbox.items;
  const items = all === null ? null : initiativeId ? all.filter((i) => i.initiative_id === initiativeId) : all;
  const sorted = sortInbox(items ?? []);

  // After an action resolves an item the list shifts. Focus goes to the item
  // now at the same place (the next one), else to the list's heading, so a
  // keyboard user is not dropped at the top of the page.
  //
  // Applied after the list re-renders from the reloaded inbox, not on a
  // timer: the timer ran before the replacement row mounted and focus fell
  // to <body> (UX pass 2026-12). The timer stays as the first attempt.
  const pendingFocus = useRef<{ index: number; resolved: string } | null>(null);
  const focusAt = (index: number): boolean => {
    const root = rootRef.current;
    if (!root) return false;
    const rows = root.querySelectorAll<HTMLElement>("li.inbox-item");
    const target = rows.length > 0 ? rows[Math.min(index, rows.length - 1)] : root.querySelector<HTMLElement>(".inbox-empty, .inbox-heading");
    if (!target || !target.isConnected) return false;
    target.focus();
    return document.activeElement === target;
  };
  const refocus = (index: number, resolved: string) => {
    pendingFocus.current = { index, resolved };
    setTimeout(() => {
      if (pendingFocus.current !== null) focusAt(pendingFocus.current.index);
    }, 0);
  };
  // The reloaded list is the one to land in; the row focused by the timer
  // may be the one just resolved, about to be replaced.
  // Pending until the resolved item is gone from the list: a poll that still
  // holds it must not use up the refocus (red-team review).
  useEffect(() => {
    const p = pendingFocus.current;
    if (p === null || (all ?? []).some((i) => i.id === p.resolved)) return;
    focusAt(p.index);
    pendingFocus.current = null;
  }, [all]);

  const perform = async (item: InboxItem, action: InboxAction, index: number) => {
    if (busy[item.id]) return;
    const refusal = inboxActionError(action, projectId);
    if (refusal) {
      setErrors((e) => ({ ...e, [item.id]: refusal }));
      announce(refusal);
      return;
    }
    let toSend = action;
    if (needsAnswer(action)) {
      const text = (answers[item.id] ?? "").trim();
      if (!text) {
        setErrors((e) => ({ ...e, [item.id]: "Type an answer first." }));
        return;
      }
      toSend = withAnswer(action, text);
    }
    setBusy((b) => ({ ...b, [item.id]: action.label }));
    setErrors((e) => ({ ...e, [item.id]: "" }));
    let ok = false;
    try {
      await runInboxAction(toSend, projectId);
      ok = true;
      announce(`${action.label}: done.`);
    } catch (e) {
      const msg = errMessage(e);
      setErrors((prev) => ({ ...prev, [item.id]: msg }));
      announce(`${action.label}: ${msg}`);
    }
    // Busy lasts until the list has been reread: a second click in the gap
    // would resend the action against an item that has already gone.
    try {
      await onReload();
    } finally {
      setBusy((b) => {
        const next = { ...b };
        delete next[item.id];
        return next;
      });
    }
    if (ok) {
      refocus(index, item.id);
    }
  };

  return (
    <div className="phase-page inbox-page" ref={rootRef}>
      <PhaseHeader
        title="Inbox"
        purpose={initiativeId ? "What is waiting on you in this initiative." : "Everything waiting on you, across every initiative."}
      />
      {initiativeId && (
        <p>
          <a className="inbox-scope-link" href="#/inbox">
            Show every initiative
          </a>
        </p>
      )}

      {inbox.missing && (
        <p className="muted inbox-empty" role="status">
          This daemon has no Inbox yet (it predates autopilot). What needs you is on each initiative's Define
          page, and the sidebar's Needs you rows count it.
        </p>
      )}
      {!inbox.missing && inbox.error && (
        <p className="error inbox-error" role="alert">
          {all === null ? "The inbox could not be loaded: " : "The inbox could not be refreshed, showing the last one: "}
          {inbox.error}{" "}
          <button type="button" className="cs-secondary" onClick={() => void onReload()}>
            Retry
          </button>
        </p>
      )}
      {!inbox.missing && !inbox.error && items === null && <p className="muted">Loading…</p>}
      {!inbox.missing && items !== null && sorted.length === 0 && !inbox.error && (
        <p className="muted inbox-empty" tabIndex={-1}>{INBOX_EMPTY}</p>
      )}

      {sorted.length > 0 && (
        <section aria-labelledby="inbox-heading">
          <h2 id="inbox-heading" className="section-title inbox-heading" tabIndex={-1}>
            Waiting on you ({sorted.length})
          </h2>
          <ul className="inbox-list">
            {sorted.map((item, index) => {
              const actions = itemActions(item);
              const href = itemHref(item);
              const working = busy[item.id];
              const answerAction = actions.find(needsAnswer);
              return (
                <li key={item.id} className="inbox-item" data-kind={item.kind} tabIndex={-1}>
                  <div className="inbox-head">
                    <span className="idchip chip-inactive">{kindLabel(item.kind)}</span>
                    <span className="inbox-title">{item.title}</span>
                  </div>
                  {item.detail && <p className="inbox-detail">{item.detail}</p>}
                  {itemHint(item) && <p className="inbox-hint">{itemHint(item)}</p>}
                  {item.reason && (
                    <p className="inbox-reason muted">
                      Reason: <code>{item.reason}</code>
                    </p>
                  )}
                  {answerAction && (
                    <div className="inbox-answer">
                      <label htmlFor={`inbox-answer-${index}`}>Your answer for {item.title}</label>
                      <input
                        id={`inbox-answer-${index}`}
                        className="text-input"
                        value={answers[item.id] ?? ""}
                        disabled={!!working}
                        onChange={(e) => setAnswers((a) => ({ ...a, [item.id]: e.target.value }))}
                      />
                    </div>
                  )}
                  <div className="inbox-actions">
                    {actions.map((a, i) => (
                      <button
                        key={`${a.label}-${i}`}
                        type="button"
                        className={i === 0 ? "cs-green" : "cs-secondary"}
                        disabled={!!working}
                        onClick={() => void perform(item, a, index)}
                      >
                        {working === a.label ? `${a.label}…` : a.label}
                      </button>
                    ))}
                    {href && (
                      <a className="inbox-open" href={href} aria-label={`Open ${item.title}`}>
                        Open
                      </a>
                    )}
                  </div>
                  {errors[item.id] && (
                    <p className="error" role="alert">
                      {errors[item.id]}
                    </p>
                  )}
                </li>
              );
            })}
          </ul>
        </section>
      )}
    </div>
  );
}
