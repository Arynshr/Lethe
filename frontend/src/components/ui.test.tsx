import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { api } from "../api/endpoints";
import { ErrorNote, Guarantee, Status } from "./ui";
import { hardwareLabel } from "../lib/hardware";
import { NewRepair } from "../features/repairs/new-repair";
import { ParameterFields } from "./parameter-fields";

afterEach(() => vi.restoreAllMocks());

describe("server-owned evidence rendering", () => {
  it("makes approximate guarantees and failed rules visible", () => {
    render(<><Guarantee value="approximate" /><Status value="fail" /></>);
    expect(screen.getByText("approximate")).toHaveClass("solid");
    expect(screen.getByText("fail")).toBeVisible();
  });

  it("shows the safe server error code and message", () => {
    render(<ErrorNote error={new ApiError("base_moved", "the model moved", "abc123")} />);
    expect(screen.getByRole("alert")).toHaveTextContent("base_moved — the model moved");
  });

  it("uses the mandatory local GPU ineligibility wording", () => {
    expect(hardwareLabel("gpu")).toBe("Requires GPU — unavailable on CPU");
  });

  it("loads a forget file without rendering its sample IDs", async () => {
    vi.spyOn(api, "projects").mockResolvedValue({ items: [] });
    const { container } = render(<NewRepair />);
    const canary = "CANARY_SAMPLE_ID_NEVER_RENDER";
    const input = screen.getByLabelText("Sample ID file");
    fireEvent.change(input, { target: { files: [new File([`${canary}\nother-id\n`], "forget.txt", { type: "text/plain" })] } });
    await waitFor(() => expect(screen.getByText("2 IDs loaded")).toBeVisible());
    expect(container.textContent).not.toContain(canary);
    expect(container.querySelector("textarea")).toBeNull();
    fireEvent.click(screen.getByText("Remove file"));
    expect(screen.queryByText("2 IDs loaded")).toBeNull();
  });

  it("renders numeric parameter controls from the server schema", () => {
    render(<ParameterFields schema={{ steps: { type: "integer", minimum: 1, maximum: 20, default: 4 } }} values={{ steps: 4 }} onChange={() => undefined} />);
    const input = screen.getByLabelText("steps");
    expect(input).toHaveAttribute("min", "1");
    expect(input).toHaveAttribute("max", "20");
    expect(input).toHaveValue(4);
  });
});
