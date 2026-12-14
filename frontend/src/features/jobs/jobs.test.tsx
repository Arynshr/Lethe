import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import { JobDetail } from "./jobs";

afterEach(cleanup);

it("puts raw worker metrics behind an explanation", async () => {
  vi.spyOn(api, "job").mockResolvedValue({ id: "j1", type: "train", status: "succeeded", backend_type: "local", attempt: 1, error_code: null, created_at: "2026-12-14T00:00:00Z", updated_at: "2026-12-14T00:00:00Z", metrics: { train_loss: 0.12 } });
  render(<JobDetail id="j1" session={{ token: "test", role: "viewer", user_id: "u", expires_at: "" }} />);
  expect(await screen.findByText("Worker diagnostics")).toBeVisible();
  expect(screen.getByText("train loss")).not.toBeVisible();
});
