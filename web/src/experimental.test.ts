import { describe, expect, it } from "vitest";
import {
  ALL_OFF,
  ALL_ON,
  EXPERIMENTAL_FLAGS,
  experimentalSuggestion,
  integrationListed,
  resolveExperimental,
  type ExperimentalView,
} from "./experimental";
import { graphViewsFor } from "./GraphNavLinks";
import { filterCommands, paletteCommands } from "./paletteCommands";

const view = (over: Partial<ExperimentalView> = {}): ExperimentalView => ({
  flags: { ...ALL_OFF },
  in_use: [],
  enabled: { ...ALL_OFF },
  ...over,
});

describe("resolveExperimental", () => {
  it("hides everything while loading", () => {
    expect(resolveExperimental(null)).toEqual(ALL_OFF);
  });

  it("shows everything when the daemon cannot say, so no data is hidden by a failed read", () => {
    expect(resolveExperimental("unavailable")).toEqual(ALL_ON);
  });

  it("follows the daemon's enabled map", () => {
    const got = resolveExperimental(view({ enabled: { ...ALL_OFF, channels: true } }));
    expect(got.channels).toBe(true);
    expect(got.outcomes).toBe(false);
    expect(Object.keys(got).sort()).toEqual([...EXPERIMENTAL_FLAGS].sort());
  });

  it("treats a flag the daemon did not send as off", () => {
    const partial = { flags: {}, in_use: [], enabled: { outcomes: true } } as unknown as ExperimentalView;
    expect(resolveExperimental(partial).automations).toBe(false);
    expect(resolveExperimental(partial).outcomes).toBe(true);
  });
});

describe("experimentalSuggestion", () => {
  it("says nothing when no feature is only in use", () => {
    expect(experimentalSuggestion(view())).toBe("");
    expect(experimentalSuggestion(null)).toBe("");
    expect(experimentalSuggestion("unavailable")).toBe("");
  });

  it("names the flag for a feature that is in use", () => {
    const line = experimentalSuggestion(view({ in_use: ["capture"], enabled: { ...ALL_OFF, capture: true } }));
    expect(line).toContain("experimental.capture: true");
  });
});

describe("what the UI lists", () => {
  it("drops Outcomes from the Product graph group until it is on", () => {
    expect(graphViewsFor(false).map((v) => v.view)).toEqual(["gaps", "quality"]);
    expect(graphViewsFor(true).map((v) => v.view)).toEqual(["gaps", "outcomes", "quality"]);
  });

  it("drops the palette entries for the deferred pages until they are on", () => {
    const ids = (e = ALL_OFF) => paletteCommands("i1", e).map((c) => c.id);
    for (const gone of ["outcomes", "automations", "remote-runs"]) expect(ids()).not.toContain(gone);
    expect(ids({ ...ALL_OFF, outcomes: true })).toContain("outcomes");
    expect(ids({ ...ALL_OFF, automations: true })).toContain("automations");
    expect(ids({ ...ALL_OFF, openhands: true })).toContain("remote-runs");
    // Typing a node code still opens its lineage: the data is never hidden.
    expect(filterCommands(paletteCommands("i1", ALL_OFF), "i1", "OBJ-1")[0].label).toBe("Lineage of OBJ-1");
  });

  it("keeps Slack and Linear, and gates Telegram and email", () => {
    expect(integrationListed("slack", ALL_OFF)).toBe(true);
    expect(integrationListed("linear", ALL_OFF)).toBe(true);
    expect(integrationListed("telegram", ALL_OFF)).toBe(false);
    expect(integrationListed("email", ALL_OFF)).toBe(false);
    expect(integrationListed("telegram", { ...ALL_OFF, channels: true })).toBe(true);
  });
});
