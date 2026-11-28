// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { useAutopilotData } from "./useAutopilotData";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const ap = (over: Record<string, unknown> = {}) => ({
  enabled: true, driven: true, state: "running", why: "", driver_running: true, branch: "idea/x", start_branch: "main",
  merge: null, tasks: [{ code: "TASK-1", title: "t", wave: 0, status: "running", round: 1, max_rounds: 3, last_failure: "", change_set: "", park_reason: "" }], report: null,
  ...over,
});

type Answer = { status: number; body: unknown; hold?: Promise<void> };

// A fetch stub whose answer for each path can be changed between reads.
function stub(answers: Record<string, Answer>) {
  const calls: string[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const path = String(input).replace(/^https?:\/\/[^/]+/, "").split("?")[0];
    calls.push(path);
    const a = answers[path] ?? { status: 404, body: { error: "not found" } };
    if (a.hold) await a.hold;
    return new Response(JSON.stringify(a.body), { status: a.status, headers: { "Content-Type": "application/json" } });
  });
  vi.stubGlobal("fetch", fetchMock);
  return { calls, answers };
}

const inboxP = "/api/v1/projects/p1/inbox";
const apP = (i: string) => `/api/v1/projects/p1/initiatives/${i}/autopilot`;

describe("useAutopilotData", () => {
  it("keeps the last known status and flags it unavailable on a 500, never flipping to off", async () => {
    const s = stub({ [inboxP]: { status: 200, body: { items: [] } }, [apP("i1")]: { status: 200, body: ap() } });
    const { result } = renderHook(() => useAutopilotData("p1", "i1"));
    await waitFor(() => expect(result.current.status?.driven).toBe(true));
    expect(result.current.unavailable).toBe(false);

    s.answers[apP("i1")] = { status: 500, body: { error: "boom" } };
    await act(async () => result.current.reload());
    expect(result.current.status?.driven).toBe(true);
    expect(result.current.unavailable).toBe(true);

    // Recovery clears the flag.
    s.answers[apP("i1")] = { status: 200, body: ap({ state: "complete" }) };
    await act(async () => result.current.reload());
    expect(result.current.unavailable).toBe(false);
    expect(result.current.status?.state).toBe("complete");
  });

  it("retries within seconds after a failed read, not at the 15 s backstop", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const s = stub({ [inboxP]: { status: 200, body: { items: [] } }, [apP("i1")]: { status: 500, body: { error: "boom" } } });
      const { result } = renderHook(() => useAutopilotData("p1", "i1"));
      await waitFor(() => expect(result.current.unavailable).toBe(true));
      s.answers[apP("i1")] = { status: 200, body: ap() };
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5100);
      });
      await waitFor(() => expect(result.current.unavailable).toBe(false));
      expect(result.current.status?.driven).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("treats only a 404 as off", async () => {
    const s = stub({ [inboxP]: { status: 200, body: { items: [] } }, [apP("i1")]: { status: 200, body: ap() } });
    const { result } = renderHook(() => useAutopilotData("p1", "i1"));
    await waitFor(() => expect(result.current.status).not.toBeNull());
    s.answers[apP("i1")] = { status: 404, body: { error: "no such route" } };
    await act(async () => result.current.reload());
    expect(result.current.status).toBeNull();
    expect(result.current.unavailable).toBe(false);
  });

  it("with no status ever read, a failure is unavailable with no status", async () => {
    stub({ [inboxP]: { status: 200, body: { items: [] } }, [apP("i1")]: { status: 500, body: { error: "boom" } } });
    const { result } = renderHook(() => useAutopilotData("p1", "i1"));
    await waitFor(() => expect(result.current.unavailable).toBe(true));
    expect(result.current.status).toBeNull();
  });

  it("drops a response that arrives after the initiative changed", async () => {
    let release: () => void = () => {};
    const hold = new Promise<void>((r) => (release = r));
    stub({
      [inboxP]: { status: 200, body: { items: [] } },
      [apP("i1")]: { status: 200, body: ap({ branch: "idea/one" }), hold },
      [apP("i2")]: { status: 200, body: ap({ branch: "idea/two" }) },
    });
    const { result, rerender } = renderHook(({ id }) => useAutopilotData("p1", id), { initialProps: { id: "i1" } });
    rerender({ id: "i2" });
    await waitFor(() => expect(result.current.status?.branch).toBe("idea/two"));
    // The slow answer for i1 lands now and must not replace i2's status.
    await act(async () => {
      release();
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(result.current.status?.branch).toBe("idea/two");
  });

  it("never shows another initiative's status while this one loads", async () => {
    let release: () => void = () => {};
    const hold = new Promise<void>((r) => (release = r));
    stub({
      [inboxP]: { status: 200, body: { items: [] } },
      [apP("i1")]: { status: 200, body: ap({ branch: "idea/one" }) },
      [apP("i2")]: { status: 200, body: ap({ branch: "idea/two" }), hold },
    });
    const { result, rerender } = renderHook(({ id }) => useAutopilotData("p1", id), { initialProps: { id: "i1" } });
    await waitFor(() => expect(result.current.status?.branch).toBe("idea/one"));
    rerender({ id: "i2" });
    expect(result.current.status).toBeNull();
    await act(async () => release());
    await waitFor(() => expect(result.current.status?.branch).toBe("idea/two"));
  });

  it("reads the inbox and the status once per reload, and tells a missing inbox from a failed one", async () => {
    const s = stub({ [apP("i1")]: { status: 200, body: ap() } });
    const { result } = renderHook(() => useAutopilotData("p1", "i1"));
    await waitFor(() => expect(result.current.inbox.missing).toBe(true));
    expect(s.calls.filter((c) => c === inboxP)).toHaveLength(1);
    expect(s.calls.filter((c) => c === apP("i1"))).toHaveLength(1);

    s.answers[inboxP] = { status: 500, body: { error: "db locked" } };
    await act(async () => result.current.reload());
    expect(result.current.inbox.missing).toBe(false);
    expect(result.current.inbox.error).toContain("db locked");
  });
});
