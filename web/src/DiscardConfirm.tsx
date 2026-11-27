import { useRef } from "react";
import InlinePanel from "./InlinePanel";

// DiscardConfirm is the one confirmation for discarding a release, used by the
// Release page and by an Inbox item's Discard action. An alertdialog: focus
// moves into it (to Cancel, the safe choice), Escape cancels, and focus goes
// back to the button that opened it.
export default function DiscardConfirm({
  busy,
  error,
  onConfirm,
  onCancel,
}: {
  busy: boolean;
  error?: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);
  return (
    <InlinePanel
      className="rel-confirm"
      role="alertdialog"
      labelledBy="rel-discard-title"
      initial={cancelRef}
      onClose={onCancel}
    >
      <p id="rel-discard-title">
        <strong>Discard this release?</strong> The release branch and its commits are removed. Your
        checkout is not touched.
      </p>
      <button className="cs-danger" disabled={busy} onClick={onConfirm}>
        {busy ? "Discarding…" : "Discard release"}
      </button>{" "}
      <button ref={cancelRef} className="cs-secondary" disabled={busy} onClick={onCancel}>
        Cancel
      </button>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
    </InlinePanel>
  );
}
