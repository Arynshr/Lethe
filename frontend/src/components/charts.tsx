import type { QualityInterval } from "../api/types";

export interface ActivityDay { day: string; forget: number; rollback: number; drift: number }
export interface DriftPoint { id: string; detected_at: string; score: number; threshold: number }

/** Daily totals have a text equivalent and do not imply a completion timeline. */
export function ActivityChart({ days }: { days: ActivityDay[] }) {
  if (days.length === 0) return <p className="muted">No repair requests in this period.</p>;
  const totals = days.map((d) => d.forget + d.rollback + d.drift);
  const max = Math.max(1, ...totals);
  const width = 840;
  const chartHeight = 146;
  const slot = width / days.length;
  return <div className="activity-chart">
    <div className="chart-legend"><span><i className="legend-forget" />Forget</span><span><i className="legend-rollback" />Rollback</span><span><i className="legend-drift" />Drift</span></div>
    <svg viewBox={`0 0 ${width} 170`} role="img" aria-label="Daily repair requests opened over the last 30 days" preserveAspectRatio="none">
      <line x1="0" y1={chartHeight} x2={width} y2={chartHeight} className="chart-baseline" />
      {days.map((d, i) => {
        let bottom = chartHeight;
        return <g key={d.day}>
          {([["forget", d.forget], ["rollback", d.rollback], ["drift", d.drift]] as const).map(([kind, count]) => {
            const height = count / max * (chartHeight - 12);
            bottom -= height;
            return <rect key={kind} className={`chart-${kind}`} x={i * slot + slot * 0.19} y={bottom} width={slot * 0.62} height={height} rx="2" />;
          })}
        </g>;
      })}
    </svg>
    <div className="chart-endpoints"><span>{days[0]!.day}</span><span>{days[days.length - 1]!.day}</span></div>
    <p className="chart-total">{totals.reduce((a, b) => a + b, 0)} requests opened</p>
    <details><summary>View daily values</summary><div className="wrap"><table className="table" aria-label="Daily repair requests"><thead><tr><th>Date</th><th>Forget</th><th>Rollback</th><th>Drift</th></tr></thead><tbody>{days.map((d) => <tr key={d.day}><td>{d.day}</td><td>{d.forget}</td><td>{d.rollback}</td><td>{d.drift}</td></tr>)}</tbody></table></div></details>
  </div>;
}

export function IntervalPlot({ label, value, unit }: { label: string; value: QualityInterval; unit: "points" | "percent" | "ratio" }) {
  if (![value.point, value.ci_low, value.ci_high].every(Number.isFinite)) return <p>{label}: not measured</p>;
  const multiplier = unit === "ratio" ? 1 : 100;
  const low = value.ci_low * multiplier;
  const high = value.ci_high * multiplier;
  const point = value.point * multiplier;
  const min = Math.min(0, low, point);
  const max = Math.max(0, high, point);
  const span = Math.max(0.01, max - min);
  const x = (n: number) => 18 + (n - min) / span * 284;
  const digits = unit === "ratio" ? 3 : 1;
  return <div className="interval-plot">
    <div className="interval-label"><strong>{label}</strong><span>{point.toFixed(digits)} {unit} <small>[{low.toFixed(digits)}, {high.toFixed(digits)}] · {value.n} rows</small></span></div>
    <svg viewBox="0 0 320 35" role="img" aria-label={`${label}: ${point.toFixed(digits)} ${unit}, interval ${low.toFixed(digits)} to ${high.toFixed(digits)}`}>
      <line x1={x(0)} y1="3" x2={x(0)} y2="31" className="interval-zero" />
      <line x1={x(low)} y1="18" x2={x(high)} y2="18" className="interval-range" />
      <line x1={x(low)} y1="11" x2={x(low)} y2="25" className="interval-cap" />
      <line x1={x(high)} y1="11" x2={x(high)} y2="25" className="interval-cap" />
      <circle cx={x(point)} cy="18" r="5" className="interval-point" />
    </svg>
  </div>;
}

export function DriftTrend({ events }: { events: DriftPoint[] }) {
  const points = events.filter((e) => Number.isFinite(e.score) && Number.isFinite(e.threshold)).slice().sort((a, b) => a.detected_at.localeCompare(b.detected_at));
  if (points.length === 0) return <p className="muted">No drift checks to chart yet.</p>;
  const max = Math.max(0.01, ...points.flatMap((e) => [e.score, e.threshold]));
  const x = (i: number) => 16 + i / Math.max(1, points.length - 1) * 608;
  const y = (v: number) => 142 - v / max * 118;
  const line = (select: (point: DriftPoint) => number) => points.map((e, i) => `${x(i)},${y(select(e))}`).join(" ");
  const latest = points[points.length - 1]!;
  return <div className="drift-trend"><div className="chart-legend"><span><i className="legend-forget" />KS score</span><span><i className="legend-drift" />Recorded threshold</span></div>
    <svg viewBox="0 0 640 160" role="img" aria-label="Drift score and threshold for recent checks">
      <line x1="16" y1="142" x2="624" y2="142" className="chart-baseline" />
      <polyline points={line((e) => e.threshold)} className="drift-threshold" />
      <polyline points={line((e) => e.score)} className="drift-score" />
      {points.map((e, i) => <circle key={e.id} cx={x(i)} cy={y(e.score)} r="3.5" className="drift-dot" />)}
    </svg>
    <p className="chart-total">Latest score {latest.score.toFixed(3)} · threshold {latest.threshold.toFixed(3)}</p>
    <details><summary>View plotted values</summary><div className="wrap"><table className="table" aria-label="Drift trend values"><thead><tr><th>Check</th><th>KS score</th><th>Threshold</th></tr></thead><tbody>{points.map((e) => <tr key={e.id}><td>{e.detected_at}</td><td>{e.score.toFixed(3)}</td><td>{e.threshold.toFixed(3)}</td></tr>)}</tbody></table></div></details>
  </div>;
}
