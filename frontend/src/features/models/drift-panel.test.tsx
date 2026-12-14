import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../../api/endpoints";
import type { DriftEvent, Session } from "../../api/types";
import { DriftPanel, RECOMMENDATION_HELP, basisNote } from "./drift-panel";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const event = (over: Partial<DriftEvent>): DriftEvent => ({
  id: "e1", model_id: "m", detector: "ks", score: 0.31, threshold: 0.01, triggered: true, recommendation: "review", evidence_basis: "labelled",
  regression: false, batch_n: 300, current_accuracy: 0.7, rollback_accuracy: 0.71, delta_accuracy_ci: { low: -0.04, high: 0.06 },
  detected_at: "2026-12-12T10:00:00Z", repair_id: null, ...over,
});
const session = (role: Session["role"]): Session => ({ token: "t", role, email: "a@b.c", expires_at: 9e9 }) as unknown as Session;

describe("drift panel", () => {
  it("shows the server-derived decision, the evidence basis and aggregate numbers only", async () => {
    vi.spyOn(api, "driftEvents").mockResolvedValue({ next_cursor: "", items: [
      event({}),
      event({ id: "e2", recommendation: "rollback", regression: true, delta_accuracy_ci: { low: 0.15, high: 0.35 }, rollback_accuracy: 0.85, current_accuracy: 0.6, repair_id: "11111111-2222-3333-4444-555555555555" }),
      event({ id: "e3", recommendation: "rollback", evidence_basis: "covariate_only", batch_n: null, current_accuracy: null, rollback_accuracy: null, delta_accuracy_ci: undefined }),
    ] });
    render(<DriftPanel projectId="p" modelId="m" session={session("viewer")} />);
    await waitFor(() => expect(screen.getAllByText("rollback")).toHaveLength(2));
    fireEvent.click(screen.getByText("Inspect check details"));
    expect(screen.getByText("review")).toBeVisible();
    expect(screen.getByText("-4.0 to 6.0 pts")).toBeVisible();
    expect(screen.getByText("15.0 to 35.0 pts")).toBeVisible();
    expect(screen.getByRole("link", { name: "11111111" })).toHaveAttribute("href", "#/repairs/11111111-2222-3333-4444-555555555555");
    expect(screen.getByText("covariate_only")).toHaveAttribute("title", basisNote(event({ evidence_basis: "covariate_only" })));
  });

  it("shows the frozen baseline and marks a measured drop below it", async () => {
    vi.spyOn(api, "driftEvents").mockResolvedValue({ next_cursor: "", items: [
      event({ id: "d1", current_accuracy: 0.62, baseline_accuracy: 0.95, baseline_degraded: true }),
      event({ id: "d2", current_accuracy: 0.94, baseline_accuracy: 0.95, baseline_degraded: false }),
      event({ id: "d3", baseline_accuracy: null, baseline_degraded: null }),
    ] });
    render(<DriftPanel projectId="p" modelId="m" session={session("viewer")} />);
    await waitFor(() => expect(screen.getAllByText("95.0%")).toHaveLength(2));
    fireEvent.click(screen.getByText("Inspect check details"));
    expect(screen.getAllByText("below baseline")).toHaveLength(1);
  });

  it("shows score against the recorded threshold before detailed values", async () => {
    vi.spyOn(api, "driftEvents").mockResolvedValue({ next_cursor: "", items: [event({})] });
    render(<DriftPanel projectId="p" modelId="m" session={session("viewer")} />);
    expect(await screen.findByRole("img", { name: /Drift score and threshold/ })).toBeVisible();
    expect(screen.getByText("Inspect check details")).toBeVisible();
    expect(screen.getByRole("table", { name: "Drift check details", hidden: true })).not.toBeVisible();
  });

  it("states that an earlier version is not shown to be better without labels", () => {
    expect(basisNote(event({ evidence_basis: "covariate_only" }))).toMatch(/nothing shows an earlier version performs better/);
    expect(RECOMMENDATION_HELP.review).toMatch(/No repair was created/);
  });

  it("hides the upload for viewers and shows it for operators (the server still enforces the role)", async () => {
    vi.spyOn(api, "driftEvents").mockResolvedValue({ items: [], next_cursor: "" });
    const { unmount } = render(<DriftPanel projectId="p" modelId="m" session={session("viewer")} />);
    await waitFor(() => expect(screen.getByText("No drift checks yet.")).toBeVisible());
    expect(screen.queryByLabelText("Drift batch file")).toBeNull();
    unmount();
    render(<DriftPanel projectId="p" modelId="m" session={session("operator")} />);
    expect(await screen.findByLabelText("Drift batch file")).toBeVisible();
  });

  it("uploads the chosen file for this model and project", async () => {
    vi.spyOn(api, "driftEvents").mockResolvedValue({ items: [], next_cursor: "" });
    const up = vi.spyOn(api, "uploadDriftBatch").mockResolvedValue({});
    render(<DriftPanel projectId="p1" modelId="m1" session={session("operator")} />);
    const file = new File(["x"], "batch.safetensors");
    fireEvent.change(await screen.findByLabelText("Drift batch file"), { target: { files: [file] } });
    fireEvent.click(screen.getByText("Check batch"));
    await waitFor(() => expect(up).toHaveBeenCalledWith("p1", "m1", file));
    expect(await screen.findByRole("status")).toHaveTextContent("Batch queued");
  });
});
