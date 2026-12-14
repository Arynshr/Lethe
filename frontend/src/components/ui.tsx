import { cloneElement, isValidElement, useId, useState, type ReactElement, type ReactNode } from "react";
import type { ApiError } from "../api/client";
import { label } from "../lib/format";

type Tone = "ok" | "warn" | "bad" | "info" | "";
const TONES = new Map<string, Tone>(Object.entries({
  succeeded: "ok", completed: "ok", current: "ok", ready: "ok", enabled: "ok", exact: "ok",
  running: "info", evaluating: "info", queued: "", pending: "", strategy_selected: "info", candidate: "info",
  pending_approval: "warn", stale: "warn", approximate: "warn",
  failed: "bad", rejected: "bad", infeasible: "bad", cancelled: "", superseded: "", disabled: "",
  triggered: "warn", below_baseline: "bad", review: "warn", rollback: "info", none: "",
}));

export function Status({ value }: { value: string }) {
  return <span className={`badge ${TONES.get(value) ?? ""}`}>{label(value)}</span>;
}

/** Stored guarantee, verbatim; approximate gets a visible solid badge (SEC-UI-08). */
export function Guarantee({ value }: { value: string | null }) {
  if (!value) return <span className="muted">—</span>;
  return <span className={`badge ${value === "exact" ? "ok" : "warn solid"}`}>{value}</span>;
}

export function Btn(p: { children: ReactNode; onClick?: () => void; kind?: "primary" | "danger" | "ghost"; disabled?: boolean; type?: "button" | "submit" }) {
  return <button type={p.type ?? "button"} className={`btn ${p.kind ?? ""}`} onClick={p.onClick} disabled={p.disabled}>{p.children}</button>;
}

export function PageHead({ title, sub, children }: { title: string; sub?: string; children?: ReactNode }) {
  return (
    <div className="head">
      <div><h1>{title}</h1>{sub && <div className="sub">{sub}</div>}</div>
      <div className="row">{children}</div>
    </div>
  );
}

/** Errors show code + safe message only (SEC-UI-10). */
export function ErrorNote({ error }: { error: ApiError | null }) {
  if (!error) return null;
  return (
    <div className="notice bad" role="alert">
      <span className="mono">{error.code}</span> — {error.message}
      {error.requestId && <span className="mono muted"> · {error.requestId.slice(0, 8)}</span>}
    </div>
  );
}

export function Empty({ children }: { children: ReactNode }) { return <div className="empty">{children}</div>; }

export function Table({ head, children, name }: { head: string[]; children: ReactNode; name?: string }) {
  return (
    <div className="wrap">
      <table className="table" aria-label={name}>
        <thead><tr>{head.map((h) => <th key={h}>{h}</th>)}</tr></thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

export function Field({ label: l, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  const id = useId();
  const control = isValidElement(children) ? cloneElement(children as ReactElement<{ id?: string }>, { id }) : children;
  return <div className="field"><label htmlFor={id}>{l}</label>{control}{hint && <span className="hint">{hint}</span>}</div>;
}

/** Two-step confirm without modals: first click arms, second confirms. */
export function Confirm({ children, onConfirm, kind, disabled }: { children: ReactNode; onConfirm: () => void; kind?: "primary" | "danger"; disabled?: boolean }) {
  const [armed, setArmed] = useState(false);
  if (!armed) return <Btn kind={kind} disabled={disabled} onClick={() => setArmed(true)}>{children}</Btn>;
  return (
    <span className="row">
      <Btn kind={kind} onClick={() => { setArmed(false); onConfirm(); }}>Confirm</Btn>
      <Btn kind="ghost" onClick={() => setArmed(false)}>Back</Btn>
    </span>
  );
}

export function Kpi({ value, label: l, tone }: { value: ReactNode; label: string; tone?: "ok" | "warn" | "bad" }) {
  return <div className={`kpi ${tone ?? ""}`}><b>{value}</b><span>{l}</span></div>;
}

const FLOW: readonly string[] = ["pending", "strategy_selected", "running", "evaluating", "pending_approval", "completed"];

/** Repair lifecycle position; display only — the server owns every transition. */
export function StatusTrack({ status }: { status: string }) {
  const idx = FLOW.indexOf(status);
  const ended = idx < 0;
  return (
    <ol className="track" aria-label="Repair progress">
      {FLOW.map((s, i) => {
        const cls = ended ? "" : i < idx || status === "completed" ? "done" : i === idx ? "now" : "";
        return <li key={s} className={cls} aria-current={cls === "now" ? "step" : undefined}><span className="dot">{cls === "done" ? "✓" : i + 1}</span>{label(s)}</li>;
      })}
      {ended && <li className="stop"><span className="dot">!</span>{label(status)}</li>}
    </ol>
  );
}

/** Informational setup steps; gating stays server-side. */
export function Stepper({ steps, current }: { steps: string[]; current: number }) {
  return (
    <ol className="track" aria-label="Setup progress">
      {steps.map((s, i) => (
        <li key={s} className={i < current ? "done" : i === current ? "now" : ""} aria-current={i === current ? "step" : undefined}>
          <span className="dot">{i < current ? "✓" : i + 1}</span>{s}
        </li>
      ))}
    </ol>
  );
}
