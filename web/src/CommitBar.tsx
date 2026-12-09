export default function CommitBar({
  explanation,
  actionLabel,
  onAction,
  secondary,
  disabled = false,
}: {
  explanation: string;
  actionLabel: string;
  onAction: () => void;
  secondary?: { label: string; onAction: () => void; disabled?: boolean };
  // The action exists but would be refused right now; the explanation says why.
  disabled?: boolean;
}) {
  return (
    <div className="commit-bar">
      <span className="commit-explanation">{explanation}</span>
      {secondary && (
        <button className="commit-secondary" onClick={secondary.onAction} disabled={secondary.disabled}>
          {secondary.label}
        </button>
      )}
      <button className="commit-action" onClick={onAction} disabled={disabled}>
        {actionLabel}
      </button>
    </div>
  );
}
