import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import type { Repair } from "../../api/types";
import { RepairList } from "./repair-list";

afterEach(cleanup);

it("keeps review requests in a keyboard-accessible queue", async () => {
  const row = (id: string, status: Repair["status"]): Repair => ({ id, type: "rollback", status, project_id: "p", target_model_id: "m", base_model_version_id: "v", rollback_to_version_id: "v", strategy_id: null, required_guarantee: "any", guarantee: null, path_taken: null, infeasible_code: null, unknown_count: null, already_forgotten_count: null, forgotten_count: null, candidate_model_version_id: null, candidate_dataset_version_id: null, requested_by: "u", approved_by: null, created_at: "2026-12-14T00:00:00Z", approximate: false });
  vi.spyOn(api, "repairs").mockResolvedValue({ items: [row("r1", "pending_approval"), row("r2", "completed")], next_cursor: "" });
  render(<RepairList session={{ token: "test", role: "viewer", user_id: "u", expires_at: "" }} />);
  fireEvent.click(await screen.findByRole("button", { name: "Awaiting review" }));
  expect(api.repairs).toHaveBeenLastCalledWith("", "pending_approval");
  expect(await screen.findByRole("link", { name: /rollback request.*pending approval/i })).toHaveAttribute("href", "#/repairs/r1");
  expect(screen.queryByRole("link", { name: /completed/i })).toBeNull();
});
