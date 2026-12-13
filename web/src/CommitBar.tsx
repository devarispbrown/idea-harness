import { useEffect, useState } from "react";

export default function CommitBar({
  explanation,
  actionLabel,
  onAction,
  secondary,
  disabled = false,
}: {
  explanation: string;
  actionLabel: string;
  onAction: () => void | Promise<void>;
  secondary?: { label: string; onAction: () => void | Promise<void>; disabled?: boolean };
  // The action exists but would be refused right now; the explanation says why.
  disabled?: boolean;
}) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  // A refusal belongs to the state it was refused in: once the page says
  // something different (the explanation changed, the action was enabled or
  // disabled), the old message is stale.
  useEffect(() => {
    setError("");
  }, [explanation, disabled, actionLabel]);
  // The handlers are async and post to the daemon, which can refuse (400/409).
  // An unhandled rejection used to surface as a console error and no message;
  // a refusal is an expected outcome, so it is shown here instead. Both buttons
  // wait while a call is in flight, so a double click cannot send it twice.
  const run = (fn: () => void | Promise<void>) => async () => {
    if (busy) return;
    setError("");
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="commit-bar">
      <span className="commit-explanation">{explanation}</span>
      {error && (
        <span className="commit-error error" role="alert">
          {error}
        </span>
      )}
      {secondary && (
        <button className="commit-secondary" onClick={run(secondary.onAction)} disabled={busy || secondary.disabled}>
          {secondary.label}
        </button>
      )}
      <button className="commit-action" onClick={run(onAction)} disabled={busy || disabled}>
        {actionLabel}
      </button>
    </div>
  );
}
