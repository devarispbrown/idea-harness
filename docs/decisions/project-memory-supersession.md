# Project memory: supersession and provenance

Status: accepted. Schema change (migration 54).

## Problem

`project_memory` was append-only. The only writer is `ResolveDecision`. A decision that is
reopened and resolved again (the only way to change an answer) left the old
`DEC-n: question → old answer` in model context next to the new one, and a reopened decision kept
its old answer in context as "authoritative — do not contradict" while the decision was open.

## Decision

- Each entry records provenance: `source_kind` (`decision`), `source_id` (the decision id),
  `initiative_id`, `actor` (who resolved it).
- Supersession trigger: the decision's own lifecycle, not text comparison. `ReopenDecision`
  sets `invalidated_at` on the decision's live entries; `ResolveDecision` marks any not-yet-superseded
  entry for the same decision `superseded_by = <new entry id>` (setting `invalidated_at` if still
  null) in the same transaction as the resolve. No LLM contradiction detection.
- `ListProjectMemory` (the context path) returns only rows with `invalidated_at IS NULL`.
  `ListProjectMemoryHistory` returns everything. Rows are never deleted.
- Migration 54 is additive (`ALTER TABLE ADD COLUMN` with defaults plus an index on
  `(source_kind, source_id)`; migration 54 has not shipped in a tag, so the backfill lives in it).
- Legacy backfill, conservative. `ResolveDecision` wrote `code: question → resolution`, cut at 400
  bytes. A pre-54 row is linked to a decision only when exactly one decision's
  `code || ': ' || question || ' → '` is a prefix of its body. Linked rows whose decision is no
  longer decided are invalidated. Linked rows that no longer match the decision's current
  resolution (judged only when the expected body fits in 400 bytes) are marked superseded by the
  newest matching row, and duplicates keep only the newest valid row.
- Left untouched, and therefore still valid: rows whose prefix matches zero or several decisions
  (same code and question in two initiatives), and rows whose text was truncated. Manual remedy:
  `UPDATE project_memory SET invalidated_at = <unix ms> WHERE id = '<entry id>';`

## Rejected

- Keying live supersession on the `DEC-n` text: codes repeat across initiatives (the backfill
  uses it only when the full prefix is unambiguous).
- Superseding by similarity or contradiction detection: non-deterministic, out of scope.
- Deleting old rows: loses the audit trail.

## Not done

Memory is not exposed through the CLI, HTTP API or web UI today, so there is no surface to update
(`docs/openapi.yaml` is unchanged). The history query exists at the store layer for a later surface.

## Rollback

Code-only: revert the commit. The new columns are nullable or defaulted and unread by older code, so
a database upgraded to 54 keeps working on the previous binary (it would again feed every row,
including invalidated ones, to the model, which is the old behaviour). To undo data effects without
reverting: `UPDATE project_memory SET invalidated_at = NULL, superseded_by = ''`.
Dropping the columns is not needed.
