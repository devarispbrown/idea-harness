import type { AutopilotCommit, AutopilotStatus } from "./autopilotApi";
import { roundLabel, statusLabel, tasksOf, type NextView } from "./autopilot";
import { autopilotTaskLabel, shortSha, tasksByWave, waveProgress } from "./buildLogic";

// CommitList is the release branch's commits, one per applied change set.
// Build and Verify both show it.
export function CommitList({ commits }: { commits: AutopilotCommit[] }) {
  return (
    <section className="ap-commits" aria-label="Commits">
      <h2 className="section-title">Commits</h2>
      {commits.length === 0 ? (
        <p className="muted">No commits yet.</p>
      ) : (
        <ul className="ap-commit-list">
          {commits.map((c, i) => (
            <li key={`${c.change_set}-${i}`}>
              {c.sha ? <code className="ap-sha">{shortSha(c.sha)}</code> : <span className="muted">no commit</span>}{" "}
              <span className="ap-commit-task">{c.task}</span>
              {c.change_set && <span className="muted"> · {c.change_set}</span>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

// AutopilotBuild is Build's read-only progress view while autopilot is on
// (AC-15): the run's status, its tasks by wave with status, "round N of M" and
// the last failure, and the commit list. Approve, Apply and the other buttons
// stay with the change-set cards below, and only a parked task keeps them.
export default function AutopilotBuild({
  autopilot,
  next,
  inboxHref,
  releaseHref,
}: {
  autopilot: AutopilotStatus;
  next?: NextView | null;
  inboxHref?: string;
  releaseHref?: string;
}) {
  const tasks = tasksOf(autopilot);
  const waves = tasksByWave(tasks);
  const label = statusLabel(autopilot);
  const commits = autopilot.report?.commits ?? [];
  return (
    <section className="ap-build" aria-label="Autopilot progress">
      <div className="ap-build-head">
        {label && <span className={`ap-status-label ap-tone-${label.tone}`}>{label.text}</span>}
        <span className="ap-build-count">{waveProgress(tasks)}</span>
        {autopilot.branch && (
          <span className="muted">
            on <code>{autopilot.branch}</code>
          </span>
        )}
      </div>
      {autopilot.why && <p className="ap-build-why muted">{autopilot.why}</p>}
      {next && <p className="ap-build-next">{next.action}</p>}

      {tasks.length === 0 && <p className="muted">No tasks yet.</p>}
      {waves.map((w, i) => (
        <div key={w.wave} className="ap-wave">
          <h3 className="ap-wave-title">Wave {i + 1}</h3>
          <ul className="ap-task-list">
            {w.tasks.map((t) => (
              <li key={t.code} className={`ap-task ap-task-${t.status}`} data-task={t.code}>
                <div className="ap-task-row">
                  <span className="cs-code">{t.code}</span>
                  <span className="ap-task-title">{t.title}</span>
                  <span className={`ap-task-status ap-task-status-${t.status}`}>{autopilotTaskLabel(t.status)}</span>
                  <span className="muted ap-task-round">{roundLabel(t)}</span>
                  {t.change_set && <span className="muted">{t.change_set}</span>}
                </div>
                {t.last_failure && (
                  <p className="ap-task-failure">
                    <span className="ap-task-failure-label">Last failure:</span> {t.last_failure}
                  </p>
                )}
                {t.status === "parked" && (
                  <p className="ap-task-park">
                    Parked{t.park_reason ? `: ${t.park_reason}` : ""}.{" "}
                    {inboxHref && (
                      <a className="inbox-open" href={inboxHref}>
                        Resolve in the Inbox
                      </a>
                    )}
                  </p>
                )}
              </li>
            ))}
          </ul>
        </div>
      ))}

      {(autopilot.state === "complete" || autopilot.state === "merged") && releaseHref && (
        <p>
          <a className="inbox-open" href={releaseHref}>
            {autopilot.state === "merged" ? "Release record" : "Review the release"}
          </a>
        </p>
      )}
      <CommitList commits={commits} />
    </section>
  );
}
