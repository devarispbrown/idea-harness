import { useCallback, useEffect, useRef, useState } from "react";
import { get, resource } from "./api";
import { getAutopilot, getInbox, isNotFound, type AutopilotStatus, type InboxItem } from "./autopilotApi";
import { errMessage } from "./buildLogic";
import { isDriven } from "./autopilot";
import type { BudgetStatus } from "./budget";
import { useProjectChanges } from "./useEventStream";

export interface InboxState {
  // null until the first answer (or when the daemon has no inbox).
  items: InboxItem[] | null;
  // The last failed read, "" when the last read worked.
  error: string;
  // This daemon has no /inbox (404): it predates autopilot.
  missing: boolean;
}

export interface AutopilotData {
  inbox: InboxState;
  // The status of the OPEN initiative: null while unknown, or when the daemon
  // has no autopilot endpoint (a 404 is the one answer that means "off").
  status: AutopilotStatus | null;
  // The last read failed for a reason other than a 404. `status` is then the
  // last one known, kept, never reset to "off".
  unavailable: boolean;
  // The measured-dollar cap, when autopilot drives the initiative.
  capUsd: number | null;
  // Refetch now; resolves once the reads have landed.
  reload: () => Promise<void>;
}

const EMPTY_INBOX: InboxState = { items: null, error: "", missing: false };

// useAutopilotData is the one place the shell reads autopilot's state: the
// project's Inbox and the open initiative's status (and its dollar cap),
// handed down to every page that needs them, so no page fetches them again.
// A project event refetches each resource once (useProjectChanges debounces);
// the timer is the backstop, no faster than every 15 s.
export function useAutopilotData(projectId: string, initiativeId: string): AutopilotData {
  const [inbox, setInbox] = useState<InboxState>(EMPTY_INBOX);
  const [ap, setAp] = useState<{ initiativeId: string; status: AutopilotStatus | null; unavailable: boolean }>({
    initiativeId: "",
    status: null,
    unavailable: false,
  });
  const [cap, setCap] = useState<{ initiativeId: string; usd: number | null }>({ initiativeId: "", usd: null });
  // Each load takes a ticket. A response that comes back after a newer load
  // began (the initiative or project changed meanwhile) is dropped, not shown.
  const ticket = useRef(0);

  const reload = useCallback(async () => {
    if (!projectId) return;
    const mine = ++ticket.current;
    const [inboxRes, apRes] = await Promise.all([
      getInbox(projectId).then(
        (items) => ({ ok: true as const, items }),
        (e: unknown) => ({ ok: false as const, e }),
      ),
      initiativeId
        ? getAutopilot(projectId, initiativeId).then(
            (status) => ({ ok: true as const, status }),
            (e: unknown) => ({ ok: false as const, e }),
          )
        : Promise.resolve(null),
    ]);
    if (mine !== ticket.current) return;

    if (inboxRes.ok) setInbox({ items: inboxRes.items, error: "", missing: false });
    else if (isNotFound(inboxRes.e)) setInbox({ items: null, error: "", missing: true });
    else setInbox((prev) => ({ ...prev, error: errMessage(inboxRes.e), missing: false }));

    if (!apRes) {
      setAp({ initiativeId: "", status: null, unavailable: false });
      return;
    }
    if (apRes.ok) {
      setAp({ initiativeId, status: apRes.status, unavailable: false });
      if (isDriven(apRes.status)) {
        get<BudgetStatus>(resource(projectId, initiativeId, "budget")).then(
          (b) => {
            if (mine === ticket.current) setCap({ initiativeId, usd: b?.cap_usd ?? null });
          },
          () => {
            if (mine === ticket.current) setCap({ initiativeId, usd: null });
          },
        );
      } else {
        setCap({ initiativeId, usd: null });
      }
    } else if (isNotFound(apRes.e)) {
      setAp({ initiativeId, status: null, unavailable: false });
      setCap({ initiativeId, usd: null });
    } else {
      // A failed read is not "off": keep what was known of THIS initiative.
      setAp((prev) => ({
        initiativeId,
        status: prev.initiativeId === initiativeId ? prev.status : null,
        unavailable: true,
      }));
    }
  }, [projectId, initiativeId]);

  // Another project's inbox is not this one's.
  useEffect(() => {
    ticket.current++;
    setInbox(EMPTY_INBOX);
  }, [projectId]);

  const live = useProjectChanges(projectId, reload);
  useEffect(() => {
    if (projectId) reload();
  }, [projectId, reload]);
  // The backstop timer. After a failed read the note says "retrying", so it
  // does, sooner, rather than leaving the page unavailable for a quarter minute.
  const retrying = ap.unavailable;
  useEffect(() => {
    if (!projectId) return;
    const id = setInterval(reload, retrying ? 5000 : live ? 30000 : 15000);
    return () => clearInterval(id);
  }, [projectId, reload, live, retrying]);

  // Anything read for another initiative is not this one's.
  const mine = ap.initiativeId === initiativeId;
  return {
    inbox,
    status: mine ? ap.status : null,
    unavailable: mine ? ap.unavailable : false,
    capUsd: cap.initiativeId === initiativeId ? cap.usd : null,
    reload,
  };
}
