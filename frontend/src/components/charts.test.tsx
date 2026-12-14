import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { ActivityChart, DriftTrend, IntervalPlot } from "./charts";

it("shows daily request counts as text alongside the chart", () => {
  render(<ActivityChart days={[{ day: "2026-12-12", forget: 2, rollback: 1, drift: 0 }, { day: "2026-12-13", forget: 0, rollback: 0, drift: 1 }]} />);
  fireEvent.click(screen.getByText("View daily values"));
  expect(screen.getByRole("table", { name: "Daily repair requests" })).toHaveTextContent("2026-12-12");
  expect(screen.getByRole("table", { name: "Daily repair requests" })).toHaveTextContent("2");
  expect(screen.getByText("4 requests opened")).toBeVisible();
});

it("does not draw an interval outside its own scale or imply an unmeasured result", () => {
  render(<IntervalPlot label="Retained accuracy change" value={{ point: -0.01, ci_low: -0.02, ci_high: 0, n: 50 }} unit="points" />);
  expect(screen.getByText(/-1.0 points/)).toBeVisible();
  expect(screen.getByText(/50 rows/)).toBeVisible();
  expect(screen.getByRole("img", { name: /Retained accuracy change/ })).toBeVisible();
});

it("compares drift scores with their recorded thresholds", () => {
  render(<DriftTrend events={[{ id: "a", detected_at: "2026-12-14T00:00:00Z", score: 0.3, threshold: 0.2 }, { id: "b", detected_at: "2026-12-15T00:00:00Z", score: 0.1, threshold: 0.2 }]} />);
  expect(screen.getByRole("img", { name: /Drift score and threshold/ })).toBeVisible();
  expect(screen.getByText(/Latest score 0.100/)).toBeVisible();
});
