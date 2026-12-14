import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import { Overview } from "./overview";

afterEach(cleanup);

beforeEach(() => {
  vi.spyOn(api, "overview").mockResolvedValue({ as_of: "2026-12-14T00:00:00Z", awaiting_approval: 2, in_progress: 3, recent_failed: 1,
    activity: [{ day: "2026-12-14", forget: 2, rollback: 0, drift: 0 }] });
  vi.spyOn(api, "repairs").mockResolvedValue({ items: [], next_cursor: "" });
});

it("gives a balanced path to preparation, monitoring, and review", async () => {
  render(<Overview session={{ token: "test", role: "operator", user_id: "u", expires_at: "" }} />);
  expect(await screen.findByText(/2 awaiting review/)).toBeVisible();
  expect(screen.getByRole("link", { name: /Prepare data/i })).toHaveAttribute("href", "#/data");
  expect(screen.getByRole("link", { name: /Monitor jobs/i })).toHaveAttribute("href", "#/jobs");
  expect(screen.getByRole("link", { name: /Review repairs/i })).toHaveAttribute("href", "#/repairs");
  expect(screen.getByRole("img", { name: /Daily repair requests opened/ })).toBeVisible();
});
