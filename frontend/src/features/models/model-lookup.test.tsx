import { cleanup, render, screen, fireEvent } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import { ModelLookup } from "./model-page";

afterEach(cleanup);

it("lets a viewer find a model by project and name", async () => {
  vi.spyOn(api, "projects").mockResolvedValue({ items: [{ id: "project-1", name: "Fraud models", created_at: "" }] });
  vi.spyOn(api, "models").mockResolvedValue({ items: [{ id: "model-1", project_id: "project-1", name: "Fraud classifier", current_version_id: null }], next_cursor: "" });
  render(<ModelLookup />);
  fireEvent.change(await screen.findByLabelText("Project"), { target: { value: "project-1" } });
  expect(await screen.findByRole("link", { name: /Fraud classifier/ })).toHaveAttribute("href", "#/models/model-1");
});

it("lets a viewer reach projects beyond the first page", async () => {
  vi.spyOn(api, "projects").mockImplementation(async (cursor) => cursor ? { items: [{ id: "p2", name: "Older project", created_at: "" }], next_cursor: "" } : { items: [{ id: "p1", name: "Recent project", created_at: "" }], next_cursor: "next" });
  render(<ModelLookup />);
  fireEvent.click(await screen.findByRole("button", { name: "More projects" }));
  expect(await screen.findByRole("option", { name: "Older project" })).toBeVisible();
});
