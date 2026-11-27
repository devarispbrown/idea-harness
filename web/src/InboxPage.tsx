import { useCallback, useEffect, useState } from "react";
import { announce } from "./announce";
import { getInbox, runInboxAction, type InboxAction, type InboxItem } from "./autopilotApi";
import { errMessage } from "./buildLogic";
import PhaseHeader from "./PhaseHeader";
import { INBOX_EMPTY, itemActions, kindLabel, sortInbox } from "./inbox";
import { phaseHref } from "./router";
import { useProjectChanges } from "./useEventStream";

// where an item's own page is: the release review, Build for a parked task,
// Verify for a manual criterion, Define for the judgments.
function itemHref(item: InboxItem): string {
  const id = item.initiative_id;
  if (!id) return "";
  switch (item.kind) {
    case "release":
      return `#/i/${id}/release`;
    case "parked_task":
      return phaseHref(id, "build");
    case "manual_criterion":
      return phaseHref(id, "verify");
    default:
      return phaseHref(id, "define");
  }
}

// InboxPage is the one page with every open human item (AC-14): decisions,
// questions, blocking findings, parked tasks with the reason they stopped,
// manual criteria and a release awaiting approval. It absorbs the old
// cross-initiative Needs-you queue (`#/queue` redirects here). Each item says
// what it is, why, and carries the buttons the server offers to resolve it.
export default function InboxPage({
  projectId,
  initiativeId,
}: {
  projectId: string;
  // When set, only that initiative's items (`#/i/:id/inbox`).
  initiativeId?: string;
}) {
  const [items, setItems] = useState<InboxItem[] | null>(null);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});

  const load = useCallback(async () => {
    try {
      setItems(await getInbox(projectId, initiativeId));
      setLoadError("");
    } catch (e) {
      // Keep what was shown on a failed refresh; say so only if there is
      // nothing at all.
      setItems((prev) => prev ?? []);
      setLoadError(errMessage(e));
    }
  }, [projectId, initiativeId]);

  // Refetch on change (the project's event stream); the timer is the backstop.
  const streamLive = useProjectChanges(projectId, load);
  useEffect(() => {
    load();
    const id = setInterval(load, streamLive ? 30000 : 5000);
    return () => clearInterval(id);
  }, [load, streamLive]);

  const act = async (item: InboxItem, action: InboxAction) => {
    setBusy((b) => ({ ...b, [item.id]: action.label }));
    setErrors((e) => ({ ...e, [item.id]: "" }));
    try {
      await runInboxAction(action);
      announce(`${action.label}: done.`);
    } catch (e) {
      const msg = errMessage(e);
      setErrors((prev) => ({ ...prev, [item.id]: msg }));
      announce(`${action.label}: ${msg}`);
    } finally {
      setBusy((b) => {
        const next = { ...b };
        delete next[item.id];
        return next;
      });
      await load();
    }
  };

  const sorted = sortInbox(items ?? []);

  return (
    <div className="phase-page inbox-page">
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

      {items === null && <p className="muted">Loading…</p>}
      {items !== null && sorted.length === 0 && (
        <p className="muted inbox-empty">
          {INBOX_EMPTY}
          {loadError && " (The inbox could not be loaded: " + loadError + ")"}
        </p>
      )}

      {sorted.length > 0 && (
        <ul className="inbox-list" aria-label="Items waiting on you">
          {sorted.map((item) => {
            const actions = itemActions(item);
            const href = itemHref(item);
            const working = busy[item.id];
            return (
              <li key={item.id} className="inbox-item" data-kind={item.kind}>
                <div className="inbox-head">
                  <span className="idchip chip-inactive">{kindLabel(item.kind)}</span>
                  <span className="inbox-title">{item.title}</span>
                </div>
                {item.detail && <p className="inbox-detail">{item.detail}</p>}
                {item.reason && (
                  <p className="inbox-reason muted">
                    Reason: <code>{item.reason}</code>
                  </p>
                )}
                <div className="inbox-actions">
                  {actions.map((a, i) => (
                    <button
                      key={`${a.label}-${i}`}
                      type="button"
                      className={i === 0 ? "cs-green" : "cs-secondary"}
                      disabled={!!working}
                      onClick={() => act(item, a)}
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
      )}
    </div>
  );
}
