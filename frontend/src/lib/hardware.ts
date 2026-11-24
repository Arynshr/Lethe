import type { Strategy } from "../api/types";

// Derived from the server-stored manifest field, never from anything a worker reports.
export const EXTERNAL_HARDWARE_LABEL = "External hardware required";

export function hardwareLabel(minHardware: Strategy["min_hardware"]): string {
  return minHardware === "gpu" ? EXTERNAL_HARDWARE_LABEL : "CPU";
}
