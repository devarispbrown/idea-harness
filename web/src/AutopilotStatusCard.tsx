import type { AutopilotStatus } from "./autopilotApi";
import { dollarsMeter, minutesMeter, statusLabel, type CapMeter } from "./autopilot";

function Meter({ m }: { m: CapMeter }) {
  const pct = Math.round(m.fraction * 100);
  return (
    <div className={`ap-meter ap-meter-${m.tone}`}>
      <span className="ap-meter-label">{m.label}</span>
      <div
        className="ap-meter-track"
        role="meter"
        aria-label={m.label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        aria-valuetext={m.text}
      >
        <span className="ap-meter-fill" style={{ width: `${pct}%` }} />
      </div>
      <span className="ap-meter-text">{m.text}</span>
    </div>
  );
}

// AutopilotStatusCard is the sidebar's run status: one of "Autopilot running",
// "Parked (n)", "Ready for review" or "Merged", with the cap meters (agent
// minutes, measured dollars). Nothing at all when autopilot is off.
export default function AutopilotStatusCard({
  autopilot,
  capUsd,
  releaseHref,
  inboxHref,
}: {
  autopilot: AutopilotStatus | null | undefined;
  // The measured-dollar cap (the budget endpoint's), when one applies.
  capUsd?: number | null;
  releaseHref?: string;
  inboxHref?: string;
}) {
  const label = statusLabel(autopilot);
  if (!autopilot || !label) return null;
  const minutes = minutesMeter(autopilot.report);
  const dollars = dollarsMeter(autopilot.report, capUsd);
  // Merged too: the Release page is the run's read-only record, and once
  // merged it was reachable only by typing its URL (UX pass 2026-12).
  const link =
    autopilot.state === "complete" && releaseHref
      ? { href: releaseHref, text: "Review release" }
      : autopilot.state === "merged" && releaseHref
        ? { href: releaseHref, text: "Release record" }
      : autopilot.state === "parked" && inboxHref
        ? { href: inboxHref, text: "Open Inbox" }
        : null;
  return (
    <section className="ap-status" aria-label="Autopilot" data-state={autopilot.state}>
      <span className={`ap-status-label ap-tone-${label.tone}`}>{label.text}</span>
      {autopilot.why && <span className="ap-status-why">{autopilot.why}</span>}
      {minutes && <Meter m={minutes} />}
      {dollars && <Meter m={dollars} />}
      {link && (
        <a className="ap-status-link" href={link.href}>
          {link.text}
        </a>
      )}
    </section>
  );
}
