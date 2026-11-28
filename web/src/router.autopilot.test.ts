import { describe, expect, it } from "vitest";
import { parseRoute } from "./router";

describe("autopilot routes", () => {
  it("parses the Inbox, project-wide and per initiative", () => {
    expect(parseRoute("#/inbox")).toEqual({ name: "inbox" });
    expect(parseRoute("#/p/abc/inbox")).toEqual({ name: "inbox" });
    expect(parseRoute("#/i/i1/inbox")).toEqual({ name: "inbox", id: "i1" });
  });

  it("parses the release page", () => {
    expect(parseRoute("#/i/i1/release")).toEqual({ name: "release", id: "i1" });
    expect(parseRoute("#/p/abc/i/i1/release")).toEqual({ name: "release", id: "i1" });
  });

  it("keeps the old queue route parseable so the shell can redirect it", () => {
    expect(parseRoute("#/queue")).toEqual({ name: "queue" });
  });

  it("does not claim longer or unrelated paths", () => {
    expect(parseRoute("#/inbox/extra")).toEqual({ name: "not-found", path: "inbox/extra" });
    expect(parseRoute("#/i/i1/release/extra")).toEqual({ name: "not-found", path: "i/i1/release/extra" });
  });
});
