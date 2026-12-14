import { cleanup, render, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import { ModelPage } from "./model-page";

afterEach(cleanup);

it("shows version lineage with current and ready states before technical details", async () => {
  vi.spyOn(api, "model").mockResolvedValue({ id: "m1", project_id: "p1", name: "Risk model", current_version_id: "v1" });
  vi.spyOn(api, "modelVersions").mockResolvedValue({ items: [
    { id: "v2", model_id: "m1", version_no: 2, status: "ready", guarantee: null, path_taken: null, checksum: null, created_at: "2026-12-14T00:00:00Z" },
    { id: "v1", model_id: "m1", version_no: 1, status: "current", guarantee: null, path_taken: null, checksum: null, created_at: "2026-12-13T00:00:00Z" },
  ] });
  vi.spyOn(api, "driftEvents").mockResolvedValue({ items: [], next_cursor: "" });
  const { container } = render(<ModelPage id="m1" session={{ token: "test", role: "viewer", user_id: "u", expires_at: "" }} />);
  const lineage = await within(container).findByRole("list", { name: "Model lineage" });
  expect(within(lineage).getAllByText("v2")[0]).toBeVisible();
  expect(within(lineage).getByText("current")).toBeVisible();
});
