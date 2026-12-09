import type { AutopilotStatus } from "./autopilotApi";
import { autopilotNext, statusLabel } from "./autopilot";
import { currentPill, currentStage, nextAction, nextFromToken, STAGE_LABELS, STAGE_PURPOSE, type PhaseSource } from "./phases";

// NowNext is the persistent "Now · Needs you · Next" strip (P0.1). It answers,
// at a glance and from any initiative view, the three questions a user actually
// has: what is happening, what is waiting on me, and what is the one next step.
//
// `phaseSource` drives the stage + next action (see phases.ts); `needsYou` is
// the current initiative's open judgment count (decisions + questions +
// findings), and `needsYouHref` links the count to the phase where those items
// live. Both are computed by App.tsx from the attention rollup.
export default function NowNext({
  phaseSource,
  needsYou,
  needsYouHref,
  autopilot,
  nextToken,
}: {
  phaseSource: PhaseSource;
  needsYou: number;
  needsYouHref?: string;
  // M10 S5: when autopilot drives the initiative, Now carries its status
  // (running, parked, ready for review, merged) and Next says what it is doing.
  autopilot?: AutopilotStatus | null;
  // The daemon's `GET .../next` token, when App has it: it decides Next over
  // the status-only table (nextAction).
  nextToken?: string;
}) {
  const stage = currentStage(phaseSource);
  const pill = currentPill(phaseSource.status);
  const status = statusLabel(autopilot);
  let next = autopilotNext(autopilot) ?? nextFromToken(nextToken) ?? nextAction(phaseSource);
  // "Merged. Nothing left to do." beside a Needs you count above zero read
  // as a contradiction: what is left is what only a person can check.
  if (needsYou > 0 && /Nothing left to do|^Done/.test(next.action)) {
    next = { action: "The work is done; check what only you can verify in the Inbox.", command: "idea inbox" };
  }

  const needsYouBody = (
    <>
      <span className="nn-label">Needs you</span>
      <span className="nn-count">{needsYou}</span>
    </>
  );

  return (
    <section className="now-next" aria-live="polite">
      <div className={`nn-item nn-now nn-${stage}`}>
        <span className="nn-label">Now</span>
        <span className="nn-stage">{STAGE_LABELS[stage]}</span>
        {status && <span className={`nn-state ap-tone-${status.tone}`}>{status.text}</span>}
        {!status && pill.note && (
          <span className={`nn-state nn-state-${phaseSource.status}`}>
            {pill.pill} {pill.note}
          </span>
        )}
        <span className="nn-purpose">{STAGE_PURPOSE[stage]}</span>
      </div>

      {needsYouHref ? (
        <a className={`nn-item nn-needs${needsYou > 0 ? " nn-has" : ""}`} href={needsYouHref}>
          {needsYouBody}
        </a>
      ) : (
        <div className={`nn-item nn-needs${needsYou > 0 ? " nn-has" : ""}`}>{needsYouBody}</div>
      )}

      <div className="nn-item nn-next">
        <span className="nn-label">Next</span>
        <span className="nn-action">{withCode(next.action)}</span>
        {next.command && <code className="nn-command">{next.command}</code>}
      </div>
    </section>
  );
}

// withCode renders `backticked` spans of a daemon-written sentence (autopilot's
// why, a gate's explanation) as code instead of showing raw backticks (UX pass
// 2026-12).
function withCode(text: string) {
  const parts = text.split(/`([^`]+)`/g);
  return parts.map((p, i) => (i % 2 === 1 ? <code key={i}>{p}</code> : p));
}
