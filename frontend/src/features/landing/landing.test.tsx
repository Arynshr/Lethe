import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { StatusTrack } from "../../components/ui";
import { Landing } from "./landing";

describe("landing", () => {
  it("links sign-in to the login route", () => {
    render(<Landing />);
    for (const a of screen.getAllByRole("link", { name: /sign in/i })) expect(a).toHaveAttribute("href", "#/login");
  });
  it("never claims erasure, removal of data or compliance (SEC-DATA-08)", () => {
    const { container } = render(<Landing />);
    expect(container.textContent).not.toMatch(/erase|delet|complian/i);
    expect(container.textContent).toContain("Source data and backups are not purged");
  });
  it("explains the four stages of a reviewed model change", () => {
    const { container } = render(<Landing />);
    for (const stage of ["Prepare", "Request", "Evaluate", "Approve"]) expect(within(container).getByRole("heading", { name: stage })).toBeVisible();
    expect(within(container).getByRole("img", { name: /model version.*candidate/i })).toBeVisible();
  });
});

describe("status track", () => {
  it("marks the current step and shows ended states", () => {
    const { container, rerender } = render(<StatusTrack status="pending_approval" />);
    expect(within(container).getByText("pending approval").closest("li")).toHaveAttribute("aria-current", "step");
    rerender(<StatusTrack status="rejected" />);
    expect(within(container).getByText("rejected").closest("li")).toHaveClass("stop");
  });
});
