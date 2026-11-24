import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { ErrorNote, Guarantee, Status } from "./ui";
import { hardwareLabel } from "../lib/hardware";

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
});
