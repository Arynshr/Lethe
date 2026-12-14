import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import { DataTrain } from "./workspace";

afterEach(cleanup);

it("lets an operator resume training with named models and validated dataset versions", async () => {
  vi.spyOn(api, "projects").mockResolvedValue({ items: [{ id: "p1", name: "Project Alpha", created_at: "" }] });
  vi.spyOn(api, "templates").mockResolvedValue({ version: "1", templates: [] });
  vi.spyOn(api, "strategies").mockResolvedValue({ items: [] });
  vi.spyOn(api, "models").mockResolvedValue({ items: [{ id: "m1", project_id: "p1", name: "Risk model", current_version_id: null }], next_cursor: "" });
  vi.spyOn(api, "datasets").mockResolvedValue({ items: [{ id: "d1", project_id: "p1", name: "Training set", head_version_id: "v1" }], next_cursor: "" });
  vi.spyOn(api, "datasetVersions").mockResolvedValue({ items: [{ id: "v1", dataset_id: "d1", version_no: 1, status: "head", validation_status: "valid", created_at: "" }], next_cursor: "" });
  vi.spyOn(api, "model").mockResolvedValue({ id: "m1", project_id: "p1", name: "Risk model", current_version_id: null });
  render(<DataTrain session={{ token: "test", role: "operator", user_id: "u", expires_at: "" }} />);
  fireEvent.change(await screen.findByLabelText("Project"), { target: { value: "p1" } });
  fireEvent.change(await screen.findByLabelText("Existing dataset"), { target: { value: "d1" } });
  expect(await screen.findByRole("option", { name: /Version 1.*valid/ })).toBeVisible();
  expect(await screen.findByRole("option", { name: "Risk model" })).toBeVisible();
});
