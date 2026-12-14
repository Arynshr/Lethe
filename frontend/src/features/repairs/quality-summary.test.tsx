import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import type { EvidenceReport } from "../../api/types";
import { Evidence, QualitySummary } from "./repair-detail";

afterEach(cleanup);

it("shows comparable utility, reference, and probe results with their measured intervals", () => {
  const quality: NonNullable<EvidenceReport["quality"]> = {
    retain_accuracy_change: { point: -0.01, ci_low: -0.015, ci_high: -0.005, n: 120 },
    holdout_accuracy_gap_to_reference: { point: -0.02, ci_low: -0.04, ci_high: 0, n: 80 },
    prediction_divergence: { point: 0.04, ci_low: 0.03, ci_high: 0.05, n: 80 },
    asr_base: { point: 0.8, ci_low: 0.7, ci_high: 0.9, n: 80 },
    asr_candidate: { point: 0.2, ci_low: 0.1, ci_high: 0.3, n: 80 },
    asr_reference: { point: 0.1, ci_low: 0.05, ci_high: 0.15, n: 80 },
    asr_change: { point: -0.6, ci_low: -0.7, ci_high: -0.5, n: 80 },
    asr_gap_to_reference: { point: 0.1, ci_low: 0.05, ci_high: 0.15, n: 80 },
  };
  render(<QualitySummary quality={quality} />);
  fireEvent.click(screen.getByText("View exact values"));
  expect(screen.getAllByText("Retained accuracy change")[0]).toBeVisible();
  expect(screen.getByText("-1.0 pts [-1.5, -0.5] · n=120")).toBeVisible();
  expect(screen.getByText("-2.0 pts [-4.0, 0.0] · n=80")).toBeVisible();
  expect(screen.getByText("0.040 [0.030, 0.050] · n=80")).toBeVisible();
  expect(screen.getByText("80.0% [70.0, 90.0] · n=80")).toBeVisible();
  expect(screen.getByText("20.0% [10.0, 30.0] · n=80")).toBeVisible();
  expect(screen.getByText("10.0% [5.0, 15.0] · n=80")).toBeVisible();
  expect(screen.getByText("-60.0 pts [-70.0, -50.0] · n=80")).toBeVisible();
  expect(screen.getByText("10.0 pts [5.0, 15.0] · n=80")).toBeVisible();
});

it("does not imply a backdoor result when no probe was evaluated", () => {
  render(<QualitySummary quality={{ retain_accuracy_change: { point: 0, ci_low: -0.01, ci_high: 0.01, n: 50 } }} />);
  expect(screen.queryByText("Probe attack success rate")).toBeNull();
});

it("plots measured utility with its interval and keeps uncertainty explicit", () => {
  render(<QualitySummary quality={{ retain_accuracy_change: { point: -0.01, ci_low: -0.02, ci_high: 0, n: 50 } }} />);
  expect(screen.getByRole("img", { name: /Retained accuracy change/ })).toBeVisible();
  expect(screen.getByText(/sampling uncertainty/i)).toBeVisible();
});

it("shows signed membership with the holdout rate and shared-threshold caveat", () => {
  render(<QualitySummary quality={{
    mia_advantage: { point: -0.2, ci_low: -0.3, ci_high: -0.1, n: 100 },
    holdout_member_rate: { point: 0.7, ci_low: 0.65, ci_high: 0.75, n: 100 },
  }} />);
  expect(screen.getByText(/shared threshold/i)).toBeVisible();
  expect(screen.getByText(/-20.0 pts/)).toBeVisible();
  expect(screen.getByText(/70.0%/)).toBeVisible();
});

it("shows unavailable pre-check reference evidence before approval", () => {
  const report = {
    repair: { id: "r", status: "pending_approval", attempt_no: 1, attempts_total: 1, justification_category: "backdoor", required_guarantee: "any" },
    model: {}, dataset: {}, forget_set: {}, profile: { id: "default", version: "2" },
    influence_precheck: { outcome: "inconclusive", reference_status: "unavailable", metrics: {} },
    candidate: {}, reference: { status: "available", caveat: "Comparison only" },
    comparison: [], rules: [], residual_risk: ["backdoor_unverified"], attempts: [],
    statement: "Backdoor removal unverified: probe effect was not attributable to the forget set.",
  } satisfies EvidenceReport;
  render(<Evidence report={report} />);
  expect(screen.getByText(/Pre-check reference:/)).toBeVisible();
  expect(screen.getByText("unavailable")).toBeVisible();
  expect(screen.getByText(/Backdoor removal unverified/)).toBeVisible();
});
