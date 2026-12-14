import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import { NewRepair } from "./new-repair";

afterEach(cleanup);

it("offers models by name after choosing a project", async () => {
  vi.spyOn(api, "projects").mockResolvedValue({ items: [{ id: "p1", name: "Risk", created_at: "" }] });
  vi.spyOn(api, "models").mockResolvedValue({ items: [{ id: "m1", project_id: "p1", name: "Classifier", current_version_id: "v1" }], next_cursor: "" });
  render(<NewRepair />);
  fireEvent.change(await screen.findByLabelText("Project"), { target: { value: "p1" } });
  expect(await screen.findByRole("option", { name: "Classifier" })).toBeVisible();
});
