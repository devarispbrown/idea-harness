// Pure "is the data on screen old?" rule for the shell's Updates delayed
// notice, kept apart from App.tsx like daemonStatus.ts so it is testable
// without timers or fetch.
//
// The daemon-lost banner covers one failure: no HTTP response at all. It
// says nothing when the daemon answers with errors (a 500 from the
// initiatives list), or when a laptop wakes from sleep with a page that has
// not been refetched yet -- the page looks current and is not. Freshness is
// measured from the last time the shell's own data was fetched successfully:
// a stream message only says that something changed, not that the change
// reached the screen, and the shell's backstop timer refetches at least
// every 15 s even while the stream is live, so a healthy tab never comes
// close to the threshold.

// STALE_AFTER_MS is how old the shell's data may get before the notice shows.
export const STALE_AFTER_MS = 2 * 60 * 1000;

// FRESHNESS_CHECK_MS is how often the shell re-evaluates the rule.
export const FRESHNESS_CHECK_MS = 15 * 1000;

export interface FreshnessInput {
  // daemonDown: the daemon-lost banner is up, which already says nothing
  // will update; the two never show together.
  daemonDown: boolean;
  // visible: the tab is in view. A hidden tab shows nothing to anyone.
  visible: boolean;
  // lastFreshAt: epoch ms of the last successful refresh, or null before the
  // first one (the page is still loading, not stale).
  lastFreshAt: number | null;
  now: number;
}

export function updatesDelayed(s: FreshnessInput): boolean {
  if (s.daemonDown || !s.visible || s.lastFreshAt === null) return false;
  return s.now - s.lastFreshAt > STALE_AFTER_MS;
}

// updatesDelayedText is the notice's sentence, naming the local time of the
// data on screen (HH:MM, 24-hour).
export function updatesDelayedText(lastFreshAt: number): string {
  const d = new Date(lastFreshAt);
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  return `Updates delayed — showing data from ${hh}:${mm}.`;
}

// freshAt folds per-loader success times into one: the data on screen is as
// old as its oldest required piece. Missing any required piece means the page
// has not finished its first load, which is null (not stale).
export function freshAt(successes: Record<string, number>, required: string[]): number | null {
  let oldest: number | null = null;
  for (const key of required) {
    const at = successes[key];
    if (at === undefined) return null;
    if (oldest === null || at < oldest) oldest = at;
  }
  return oldest;
}
