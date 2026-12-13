// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import CommitBar from "./CommitBar";

afterEach(cleanup);

describe("CommitBar", () => {
  it("shows a refused action as a message instead of an unhandled rejection", async () => {
    render(
      <CommitBar
        explanation="x"
        actionLabel="Approve →"
        onAction={async () => {
          throw new Error("approve refused: a finding blocks it");
        }}
      />,
    );
    fireEvent.click(screen.getByText("Approve →"));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("a finding blocks it"));
  });
});
