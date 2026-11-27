import { describe, expect, it } from "vitest";
import { autopilotTaskLabel, shortSha, tasksByWave, waveProgress } from "./buildLogic";

describe("tasksByWave", () => {
  const t = (code: string, wave: number) => ({ code, wave });

  it("groups by wave, earliest first, keeping the server's order inside a wave", () => {
    const groups = tasksByWave([t("T3", 2), t("T1", 1), t("T4", 2), t("T2", 1)]);
    expect(groups.map((g) => g.wave)).toEqual([1, 2]);
    expect(groups[0].tasks.map((x) => x.code)).toEqual(["T1", "T2"]);
    expect(groups[1].tasks.map((x) => x.code)).toEqual(["T3", "T4"]);
  });

  it("keeps the server's 0-based waves apart: wave 0 and wave 1 are two groups", () => {
    const groups = tasksByWave([t("T2", 1), t("T1", 0)]);
    expect(groups.map((g) => g.wave)).toEqual([0, 1]);
    expect(groups[0].tasks.map((x) => x.code)).toEqual(["T1"]);
  });

  it("puts a task with no wave number in the first wave rather than dropping it", () => {
    const groups = tasksByWave([{ code: "T1" } as { code: string; wave: number }, t("T2", 1)]);
    expect(groups.map((g) => g.wave)).toEqual([0, 1]);
  });

  it("is empty for no tasks", () => {
    expect(tasksByWave([])).toEqual([]);
  });
});

describe("waveProgress", () => {
  it("counts applied tasks, leaving cancelled ones out of the total", () => {
    expect(waveProgress([{ status: "applied" }, { status: "running" }, { status: "cancelled" }])).toBe("1 of 2 tasks applied");
    expect(waveProgress([{ status: "applied" }])).toBe("1 of 1 task applied");
    expect(waveProgress([])).toBe("0 of 0 tasks applied");
  });
});

describe("autopilotTaskLabel and shortSha", () => {
  it("shows a status as itself, including one it does not know", () => {
    expect(autopilotTaskLabel("parked")).toBe("parked");
    expect(autopilotTaskLabel("future_state")).toBe("future_state");
    expect(autopilotTaskLabel("")).toBe("unknown");
  });
  it("shortens a sha to seven characters", () => {
    expect(shortSha("0123456789abcdef")).toBe("0123456");
    expect(shortSha(undefined)).toBe("");
  });
});
