import { describe, expect, it } from "vitest";
import { STALE_AFTER_MS, freshAt, updatesDelayed, updatesDelayedText } from "./freshness";

const now = Date.UTC(2026, 10, 8, 14, 30);
const base = { daemonDown: false, visible: true, now };

describe("updatesDelayed", () => {
  it("is quiet while the data is younger than the threshold", () => {
    expect(updatesDelayed({ ...base, lastFreshAt: now - 15_000 })).toBe(false);
    expect(updatesDelayed({ ...base, lastFreshAt: now - STALE_AFTER_MS })).toBe(false);
  });

  it("shows once the last successful refresh is older than the threshold", () => {
    expect(updatesDelayed({ ...base, lastFreshAt: now - STALE_AFTER_MS - 1 })).toBe(true);
  });

  it("never shows together with the daemon-lost banner", () => {
    expect(updatesDelayed({ ...base, daemonDown: true, lastFreshAt: now - 10 * STALE_AFTER_MS })).toBe(false);
  });

  it("never shows in a hidden tab", () => {
    expect(updatesDelayed({ ...base, visible: false, lastFreshAt: now - 10 * STALE_AFTER_MS })).toBe(false);
  });

  it("is quiet before the first successful load (loading, not stale)", () => {
    expect(updatesDelayed({ ...base, lastFreshAt: null })).toBe(false);
  });
});

describe("freshAt", () => {
  it("is the oldest required success", () => {
    expect(freshAt({ initiatives: 300, attention: 100, other: 1 }, ["initiatives", "attention"])).toBe(100);
  });

  it("is null until every required loader has succeeded once", () => {
    expect(freshAt({ initiatives: 300 }, ["initiatives", "attention"])).toBeNull();
  });
});

describe("updatesDelayedText", () => {
  it("names the local time of the data on screen", () => {
    const at = new Date(2026, 10, 8, 9, 5).getTime();
    expect(updatesDelayedText(at)).toBe("Updates delayed — showing data from 09:05.");
  });
});
