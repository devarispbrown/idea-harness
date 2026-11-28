// AutopilotUnavailable is the small note shown while the autopilot status
// cannot be read (any failure but a 404). The page keeps the last status it
// had, and stays read-only if that status said autopilot drives the initiative.
export default function AutopilotUnavailable({ show }: { show: boolean }) {
  if (!show) return null;
  return (
    <p className="muted ap-unavailable" role="status">
      Autopilot status unavailable, retrying…
    </p>
  );
}
