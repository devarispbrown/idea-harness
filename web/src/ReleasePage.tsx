import { useCallback, useEffect, useState } from "react";
import { announce } from "./announce";
import { apiRaw, get, resource } from "./api";
import AutopilotUnavailable from "./AutopilotUnavailable";
import DiscardConfirm from "./DiscardConfirm";
import { CommitList } from "./AutopilotBuild";
import {
  approveRelease,
  discardRelease,
  type AutopilotStatus,
  type MergeOutcome,
} from "./autopilotApi";
import { autopilotOn } from "./autopilot";
import type { BudgetStatus } from "./budget";
import { diffChangeTypeLabel, errMessage, patchLines } from "./buildLogic";
import { diffStat } from "./mobileLayout";
import PhaseHeader from "./PhaseHeader";
import {
  flaggedChangeSets,
  groupByRequirement,
  HOTSPOT_LABEL,
  hotspots,
  mergeButtonLabel,
  mergeOutcomeText,
  releaseMode,
  spendSummary,
  type ReleaseChangeSet,
  type ReleaseFinding,
  type ReleaseRequirement,
  type ReleaseTask,
} from "./release";
import { isHttpUrl } from "./url";
import { useProjectChanges } from "./useEventStream";

interface DiffFile {
  path: string;
  change_type: string;
  size?: number;
  content?: string;
  patch?: string;
  patch_note?: string;
}

// One change set's diff, fetched when it is opened (the same endpoint Build
// uses): JSON with per-file patches, or plain patch text from an older daemon.
function ChangeSetDiff({ projectId, changeSet }: { projectId: string; changeSet: ReleaseChangeSet }) {
  const [open, setOpen] = useState(false);
  const [files, setFiles] = useState<DiffFile[] | null>(null);
  const [text, setText] = useState("");
  const [error, setError] = useState("");

  const toggle = async () => {
    const next = !open;
    setOpen(next);
    if (!next || files !== null || text) return;
    try {
      const raw = await apiRaw("GET", `/projects/${projectId}/change-sets/${changeSet.id}/diff`);
      try {
        const parsed = JSON.parse(raw);
        if (parsed && typeof parsed === "object") {
          setFiles(Array.isArray(parsed.files) ? parsed.files : []);
          setText(typeof parsed.patch === "string" ? parsed.patch : "");
          return;
        }
      } catch {
        /* plain text */
      }
      setFiles([]);
      setText(raw);
    } catch (e) {
      setError(errMessage(e));
    }
  };

  return (
    <div className="rel-cs">
      <button
        type="button"
        className="cs-action"
        aria-expanded={open}
        aria-label={`${open ? "Hide" : "View"} diff for ${changeSet.human_id}`}
        onClick={toggle}
      >
        {open ? "Hide diff" : "View diff"} · {changeSet.human_id}
      </button>
      {open && error && <p className="error">{error}</p>}
      {open && !error && files !== null && (
        <div className="cs-files">
          {files.length === 0 && <pre className="cs-diff">{text || "(no diff)"}</pre>}
          {files.map((f) => {
            const patch = f.patch ?? "";
            const lines = patch ? patchLines(patch) : [];
            const stat = patch ? diffStat(patch) : null;
            return (
              <div key={f.path} className="cs-file">
                <div className="cs-file-head">
                  <span className={`cs-file-badge cs-file-${f.change_type}`}>{diffChangeTypeLabel(f.change_type)}</span>
                  <span className="cs-file-path">{f.path}</span>
                  {stat && (
                    <span className="cs-file-stat">
                      <span className="cs-file-stat-add">+{stat.added}</span>{" "}
                      <span className="cs-file-stat-del">−{stat.removed}</span>
                    </span>
                  )}
                </div>
                {f.change_type === "delete" ? (
                  <div className="cs-file-deleted">file deleted</div>
                ) : lines.length > 0 ? (
                  <pre className="cs-file-content">
                    {lines.map((line, i) => (
                      <div key={i} className={`cs-diff-line cs-diff-${line.kind}`}>
                        {line.text}
                      </div>
                    ))}
                  </pre>
                ) : (
                  <>
                    {f.patch_note && <p className="muted cs-patch-note">{f.patch_note}</p>}
                    <pre className="cs-file-content">{f.content ?? ""}</pre>
                  </>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

// ReleasePage is the release review (AC-25): what autopilot built on the
// release branch, grouped by requirement, with what to read first on top, what
// it cost, and one button to merge it. When a merge was skipped or
// `autopilot.release_gate` held it, the page is where a person approves. When
// the release already merged it is a read-only record of it.
export default function ReleasePage({
  projectId,
  initiativeId,
  autopilot,
  autopilotUnavailable = false,
  onChanged,
}: {
  projectId: string;
  initiativeId: string;
  // The shell reads autopilot's status once and hands it down; this page does
  // not poll it. null is unknown, or a daemon with no autopilot endpoint.
  autopilot: AutopilotStatus | null;
  autopilotUnavailable?: boolean;
  // Called after a merge or a discard so the shell rereads the status.
  onChanged?: () => Promise<void> | void;
}) {
  const ap = autopilot;
  const [loaded, setLoaded] = useState(false);
  const [tasks, setTasks] = useState<ReleaseTask[]>([]);
  const [changeSets, setChangeSets] = useState<ReleaseChangeSet[]>([]);
  const [reqs, setReqs] = useState<ReleaseRequirement[]>([]);
  const [findings, setFindings] = useState<ReleaseFinding[]>([]);
  const [capUsd, setCapUsd] = useState<number | null>(null);
  // Which reads have failed, by source. A source that failed keeps the data it
  // last had (none, before its first success), and `ready` is what unlocks
  // Merge: the page never offers it on data it could not read.
  const [failed, setFailed] = useState<Record<string, string>>({});
  const [ready, setReady] = useState<Record<string, boolean>>({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [outcome, setOutcome] = useState<MergeOutcome | null>(null);
  const [discarded, setDiscarded] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);

  const load = useCallback(async () => {
    const base = `/projects/${encodeURIComponent(projectId)}/initiatives/${encodeURIComponent(initiativeId)}`;
    const sources: { name: string; run: () => Promise<void> }[] = [
      { name: "tasks", run: async () => setTasks((await get<ReleaseTask[]>(`${base}/tasks`)) ?? []) },
      { name: "change sets", run: async () => setChangeSets((await get<ReleaseChangeSet[]>(resource(projectId, initiativeId, "change-sets"))) ?? []) },
      { name: "requirements", run: async () => setReqs(((await get<ReleaseRequirement[]>(resource(projectId, initiativeId, "requirements"))) ?? []).filter((x) => x.status !== "removed")) },
      { name: "findings", run: async () => setFindings((await get<ReleaseFinding[]>(resource(projectId, initiativeId, "findings"))) ?? []) },
      { name: "budget", run: async () => setCapUsd((await get<BudgetStatus>(resource(projectId, initiativeId, "budget")))?.cap_usd ?? null) },
    ];
    const results = await Promise.allSettled(sources.map((s) => s.run()));
    const nextFailed: Record<string, string> = {};
    results.forEach((r, i) => {
      if (r.status === "rejected") nextFailed[sources[i].name] = errMessage(r.reason);
    });
    setFailed(nextFailed);
    setReady((prev) => {
      const next = { ...prev };
      sources.forEach((s) => {
        if (!nextFailed[s.name]) next[s.name] = true;
      });
      return next;
    });
    setLoaded(true);
  }, [projectId, initiativeId]);

  const streamLive = useProjectChanges(projectId, load);
  useEffect(() => {
    load();
    const id = setInterval(load, streamLive ? 30000 : 15000);
    return () => clearInterval(id);
  }, [load, streamLive]);

  // Hotspots come from findings and the diff is grouped by task, so Merge waits
  // for both (and the change sets the diff is made of) to have loaded at least
  // once. A later failed refresh keeps the last good data and warns.
  const dataReady = !!ready["findings"] && !!ready["tasks"] && !!ready["change sets"];
  const failedSources = Object.keys(failed).filter((k) => k !== "budget");

  const approve = async (pr: boolean) => {
    setBusy(pr ? "pr" : "merge");
    setError("");
    try {
      const out = await approveRelease(projectId, initiativeId, pr);
      setOutcome(out);
      announce(out.merged ? "Release merged." : out.pr_url ? "Pull request opened." : "Release not merged.");
    } catch (e) {
      const msg = errMessage(e);
      setError(msg);
      announce(`Release: ${msg}`);
    } finally {
      await Promise.all([load(), onChanged?.()]);
      setBusy("");
    }
  };

  const discard = async () => {
    setBusy("discard");
    setError("");
    try {
      await discardRelease(projectId, initiativeId);
      setDiscarded(true);
      setConfirmDiscard(false);
      announce("Release discarded.");
    } catch (e) {
      const msg = errMessage(e);
      setError(msg);
      announce(`Discard: ${msg}`);
    } finally {
      await Promise.all([load(), onChanged?.()]);
      setBusy("");
    }
  };

  if (!loaded) {
    return (
      <div className="phase-page">
        <PhaseHeader title="Release" purpose="What autopilot built, ready to merge." />
        <p className="muted">Loading…</p>
      </div>
    );
  }

  if (!autopilotOn(ap) || !ap) {
    return (
      <div className="phase-page">
        <PhaseHeader title="Release" purpose="What autopilot built, ready to merge." />
        <AutopilotUnavailable show={autopilotUnavailable} />
        {autopilotUnavailable && !ap ? null : (
        <p className="muted">
          Autopilot is not running this initiative, so there is no release branch to review. Changes are reviewed
          and applied on <a href={`#/i/${initiativeId}/build`}>Build</a>.
        </p>
        )}
      </div>
    );
  }

  const mode = discarded ? "pending" : releaseMode(ap);
  // Merge needs the findings and tasks it is about to ship loaded now, and
  // loaded at least once. Anything else is a page that could be hiding a hotspot.
  const mergeBlocked = !dataReady || !!failed["findings"] || !!failed["tasks"] || !!failed["change sets"];
  // The server answers 409 to approve and discard while a driver is working,
  // so they are not offered then (a refusal that does come is shown as sent).
  const driverRunning = ap.driver_running === true;
  const actionsOff = !!busy || mergeBlocked || driverRunning;
  const groups = groupByRequirement(tasks, changeSets, reqs);
  const spots = hotspots(findings, ap.report);
  const flagged = flaggedChangeSets(findings);
  const spend = spendSummary(ap.report, capUsd);
  const outcomeText = discarded ? "Release discarded." : mergeOutcomeText(ap);
  const prUrl = outcome?.pr_url ?? "";

  return (
    <div className="phase-page release-page">
      <PhaseHeader
        title="Release"
        purpose={
          mode === "merged"
            ? "A record of what merged."
            : mode === "approve"
              ? "Read the hotspots, then merge."
              : "Autopilot has not finished this release."
        }
      />

      <AutopilotUnavailable show={autopilotUnavailable} />
      {failedSources.length > 0 && (
        <p className="error rel-warning" role="alert">
          Could not load the {failedSources.join(", ")}
          {failedSources.length === 1 ? "" : " (each)"}: {failedSources.map((s) => failed[s]).join("; ")}.
          {mode === "approve" && mergeBlocked ? " Merge and Open PR stay disabled until they load." : ""}
        </p>
      )}
      <section className="rel-outcome" aria-label="Merge outcome">
        <span className="rel-branch">
          <code>{ap.branch || "(no branch)"}</code> → <code>{ap.start_branch || "(start branch)"}</code>
        </span>
        {outcomeText && <p className="rel-outcome-text">{outcomeText}</p>}
        {outcome && (
          <p className="rel-outcome-text" role="status">
            {outcome.merged
              ? `Merged${outcome.merge_sha ? ` at ${outcome.merge_sha.slice(0, 7)}` : ""}.`
              : outcome.skipped_reason
                ? `Not merged: ${outcome.skipped_reason}`
                : "Not merged."}{" "}
            {prUrl && (isHttpUrl(prUrl) ? (
              <a href={prUrl} target="_blank" rel="noreferrer">
                View pull request ↗
              </a>
            ) : (
              <span className="muted">{prUrl}</span>
            ))}
          </p>
        )}
      </section>

      {mode === "approve" && (
        <div className="rel-actions">
          <button className="cs-green rel-merge" disabled={actionsOff} onClick={() => approve(false)}>
            {busy === "merge" ? "Merging…" : mergeButtonLabel(ap.start_branch)}
          </button>
          <button className="cs-secondary" disabled={actionsOff} onClick={() => approve(true)}>
            {busy === "pr" ? "Opening…" : "Open PR"}
          </button>
          <button className="cs-secondary" disabled={!!busy || driverRunning} onClick={() => setConfirmDiscard(true)}>
            Discard
          </button>
        </div>
      )}
      {mode === "approve" && driverRunning && (
        <p className="muted" role="status">
          A driver is still running, so Merge, Open PR and Discard wait for it to stop.
        </p>
      )}
      {mode === "approve" && confirmDiscard && (
        <DiscardConfirm busy={busy === "discard"} onConfirm={discard} onCancel={() => setConfirmDiscard(false)} />
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {mode === "pending" && !discarded && (
        <p className="muted">
          {ap.why || "Autopilot is still working."} Merge becomes available once the run is complete.
        </p>
      )}

      <section className="rel-hotspots" aria-label="Hotspots">
        <h2 className="section-title">Hotspots</h2>
        {spots.length === 0 ? (
          <p className="muted">No open suppression, tamper, protected-path or manual items.</p>
        ) : (
          <ul className="rel-hotspot-list">
            {spots.map((h, i) => (
              <li key={i} className={`rel-hotspot rel-hotspot-${h.kind}`} data-kind={h.kind}>
                <span className="idchip chip-inactive">{HOTSPOT_LABEL[h.kind]}</span> <span>{h.title}</span>
                {h.detail && <pre className="cs-finding-evidence">{h.detail}</pre>}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="rel-spend" aria-label="Spend">
        <h2 className="section-title">Spend</h2>
        <dl className="rel-spend-list">
          {spend.map((l) => (
            <div key={l.label} className="rel-spend-row">
              <dt>{l.label}</dt>
              <dd>{l.value}</dd>
            </div>
          ))}
        </dl>
      </section>

      <section className="rel-diff" aria-label="Changes by requirement">
        <h2 className="section-title">Changes by requirement</h2>
        {groups.length === 0 && <p className="muted">No applied changes yet.</p>}
        {groups.map((g) => (
          <div key={g.key} className="rel-group" data-requirement={g.code}>
            <h3 className="rel-group-title">
              <span className="verify-code">{g.code}</span> <span className="rel-group-statement">{g.statement}</span>
            </h3>
            {g.changeSets.map((cs) => (
              <div key={cs.id} className={`rel-cs-wrap${flagged.has(cs.id) ? " rel-cs-flagged" : ""}`}>
                {flagged.has(cs.id) && <span className="rel-flag">Has a hotspot</span>}
                <ChangeSetDiff projectId={projectId} changeSet={cs} />
              </div>
            ))}
          </div>
        ))}
      </section>

      <CommitList commits={ap.report?.commits ?? []} />
    </div>
  );
}
