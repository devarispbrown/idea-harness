// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import CommitBar from "./CommitBar";

afterEach(cleanup);

const refuse = async () => {
  throw new Error("approve refused: a finding blocks it");
};

describe("CommitBar", () => {
  it("shows a refused action as a message instead of an unhandled rejection", async () => {
    render(<CommitBar explanation="x" actionLabel="Approve →" onAction={refuse} />);
    fireEvent.click(screen.getByText("Approve →"));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("a finding blocks it"));
  });

  it("disables both buttons while a call is in flight", async () => {
    let finish: () => void = () => {};
    const slow = () => new Promise<void>((r) => (finish = r));
    render(<CommitBar explanation="x" actionLabel="Approve →" onAction={slow} secondary={{ label: "Revise", onAction: () => {} }} />);
    fireEvent.click(screen.getByText("Approve →"));
    await waitFor(() => expect((screen.getByText("Approve →") as HTMLButtonElement).disabled).toBe(true));
    expect((screen.getByText("Revise") as HTMLButtonElement).disabled).toBe(true);
    finish();
    await waitFor(() => expect((screen.getByText("Approve →") as HTMLButtonElement).disabled).toBe(false));
  });

  it("drops a stale error once the explanation or disabled state changes", async () => {
    const { rerender } = render(<CommitBar explanation="x" actionLabel="Approve →" onAction={refuse} />);
    fireEvent.click(screen.getByText("Approve →"));
    await waitFor(() => screen.getByRole("alert"));
    rerender(<CommitBar explanation="y" actionLabel="Approve →" onAction={refuse} />);
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    fireEvent.click(screen.getByText("Approve →"));
    await waitFor(() => screen.getByRole("alert"));
    rerender(<CommitBar explanation="y" actionLabel="Approve →" onAction={refuse} disabled />);
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });
});
