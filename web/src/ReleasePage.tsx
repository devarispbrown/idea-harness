import { useCallback, useEffect, useState } from "react";
import { announce } from "./announce";
import { apiRaw, get, resource } from "./api";
import { CommitList } from "./AutopilotBuild";
import {
  approveRelease,
  discardRelease,
  getAutopilot,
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
export default function ReleasePage({ projectId, initiativeId }: { projectId: string; initiativeId: string }) {
  const [ap, setAp] = useState<AutopilotStatus | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [tasks, setTasks] = useState<ReleaseTask[]>([]);
  const [changeSets, setChangeSets] = useState<ReleaseChangeSet[]>([]);
  const [reqs, setReqs] = useState<ReleaseRequirement[]>([]);
  const [findings, setFindings] = useState<ReleaseFinding[]>([]);
  const [capUsd, setCapUsd] = useState<number | null>(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [outcome, setOutcome] = useState<MergeOutcome | null>(null);
  const [discarded, setDiscarded] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);

  const load = useCallback(async () => {
    const [a, t, c, r, f, b] = await Promise.all([
      getAutopilot(projectId, initiativeId).catch(() => null),
      get<ReleaseTask[]>(`/projects/${encodeURIComponent(projectId)}/initiatives/${encodeURIComponent(initiativeId)}/tasks`).catch(() => []),
      get<ReleaseChangeSet[]>(resource(projectId, initiativeId, "change-sets")).catch(() => []),
      get<ReleaseRequirement[]>(resource(projectId, initiativeId, "requirements")).catch(() => []),
      get<ReleaseFinding[]>(resource(projectId, initiativeId, "findings")).catch(() => []),
      get<BudgetStatus>(resource(projectId, initiativeId, "budget")).catch(() => null),
    ]);
    setAp(a);
    setTasks(t ?? []);
    setChangeSets(c ?? []);
    setReqs((r ?? []).filter((x) => x.status !== "removed"));
    setFindings(f ?? []);
    setCapUsd(b?.cap_usd ?? null);
    setLoaded(true);
  }, [projectId, initiativeId]);

  const streamLive = useProjectChanges(projectId, load);
  useEffect(() => {
    load();
    const id = setInterval(load, streamLive ? 15000 : 2500);
    return () => clearInterval(id);
  }, [load, streamLive]);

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
      setBusy("");
      await load();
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
      setBusy("");
      await load();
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
        <p className="muted">
          Autopilot is not running this initiative, so there is no release branch to review. Changes are reviewed
          and applied on <a href={`#/i/${initiativeId}/build`}>Build</a>.
        </p>
      </div>
    );
  }

  const mode = discarded ? "pending" : releaseMode(ap);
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
          <button className="cs-green rel-merge" disabled={!!busy} onClick={() => approve(false)}>
            {busy === "merge" ? "Merging…" : mergeButtonLabel(ap.start_branch)}
          </button>
          <button className="cs-secondary" disabled={!!busy} onClick={() => approve(true)}>
            {busy === "pr" ? "Opening…" : "Open PR"}
          </button>
          <button className="cs-secondary" disabled={!!busy} onClick={() => setConfirmDiscard(true)}>
            Discard
          </button>
        </div>
      )}
      {mode === "approve" && confirmDiscard && (
        <div className="rel-confirm" role="alertdialog" aria-labelledby="rel-discard-title">
          <p id="rel-discard-title">
            <strong>Discard this release?</strong> The release branch and its commits are removed. Your
            checkout is not touched.
          </p>
          <button className="cs-danger" disabled={!!busy} onClick={discard}>
            {busy === "discard" ? "Discarding…" : "Discard release"}
          </button>{" "}
          <button className="cs-secondary" disabled={!!busy} onClick={() => setConfirmDiscard(false)}>
            Cancel
          </button>
        </div>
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
