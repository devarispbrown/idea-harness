// Experimental features (milestone 10, §4.9): the deferred features the UI
// stops listing until `experimental.<name>: true` is set in harness.yaml.
//
// This decides what the UI SHOWS, never what works: every feature's API
// endpoints answer regardless, a link someone already has still opens its page,
// and a project that already uses a feature (the daemon says so in `in_use`)
// keeps it listed. GET /projects/{id}/experimental is the contract; web push
// and Slack notify-only are not experimental and never appear here.
import { get } from "./api";

export const EXPERIMENTAL_FLAGS = [
  "outcomes",
  "channels",
  "capture",
  "remote",
  "pairing",
  "automations",
  "openhands",
] as const;

export type ExperimentalFlag = (typeof EXPERIMENTAL_FLAGS)[number];
export type ExperimentalEnabled = Record<ExperimentalFlag, boolean>;

export interface ExperimentalView {
  flags: ExperimentalEnabled;
  in_use: ExperimentalFlag[];
  enabled: ExperimentalEnabled;
}

const all = (v: boolean): ExperimentalEnabled =>
  Object.fromEntries(EXPERIMENTAL_FLAGS.map((f) => [f, v])) as ExperimentalEnabled;

// Nothing listed: the default, and what the UI shows while the answer loads.
export const ALL_OFF: ExperimentalEnabled = all(false);
// Everything listed: what the UI shows when it cannot ask (an older daemon
// answers 404). Failing open is deliberate: never hide a user's data because a
// request failed.
export const ALL_ON: ExperimentalEnabled = all(true);

// integrationListed: Slack and Linear are always offered; the Telegram and
// email channels only with experimental.channels (or when already configured,
// which the daemon reports as in use).
export function integrationListed(name: string, enabled: ExperimentalEnabled): boolean {
  return (name !== "telegram" && name !== "email") || enabled.channels;
}

export const getExperimental = (projectId: string) =>
  get<ExperimentalView>(`/projects/${encodeURIComponent(projectId)}/experimental`);

// resolveExperimental is what a component acts on: `null` is still loading
// (hidden), `"unavailable"` is a failed read (shown).
export function resolveExperimental(view: ExperimentalView | null | "unavailable"): ExperimentalEnabled {
  if (view === "unavailable") return ALL_ON;
  if (!view) return ALL_OFF;
  const out = { ...ALL_OFF };
  for (const f of EXPERIMENTAL_FLAGS) out[f] = view.enabled?.[f] === true;
  return out;
}

// experimentalSuggestion is the one line Settings shows when features are on
// only because they are in use, or "" when there is nothing to suggest.
export function experimentalSuggestion(view: ExperimentalView | null | "unavailable"): string {
  if (!view || view === "unavailable" || !view.in_use?.length) return "";
  return (
    `${view.in_use.join(", ")} ${view.in_use.length === 1 ? "is" : "are"} in use here, so shown. ` +
    `Set experimental.${view.in_use[0]}: true in .idea-harness/harness.yaml to keep ${view.in_use.length === 1 ? "it" : "them"} listed on purpose.`
  );
}
