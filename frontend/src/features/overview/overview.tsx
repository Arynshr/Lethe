import { api } from "../../api/endpoints";
import type { Session } from "../../api/types";
import { Btn, Empty, ErrorNote, Guarantee, Kpi, PageHead, Status, Table } from "../../components/ui";
import { label, short, when } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

const STAGES = ["pending", "running", "evaluating", "pending_approval", "completed", "rejected"] as const;
const TERMINAL = ["completed", "rejected", "cancelled", "infeasible", "failed"];

/** Read-only summary built from existing list endpoints; no decisions are made client-side. */
export function Overview({ session }: { session: Session }) {
  const repairs = useQuery(() => api.repairs(), [], 5000);
  const jobs = useQuery(() => api.jobs(), [], 5000);
  const strategies = useQuery(() => api.strategies(), []);
  const r = repairs.data?.items ?? [];
  const j = jobs.data?.items ?? [];
  const s = strategies.data?.items ?? [];
  const n = (st: string) => r.filter((x) => x.status === st).length;
  const waiting = n("pending_approval");
  const activeRepairs = r.filter((x) => !TERMINAL.includes(x.status)).length;
  const activeJobs = j.filter((x) => x.status === "queued" || x.status === "running").length;
  const failedJobs = j.filter((x) => x.status === "failed").length;

  return (
    <>
      <PageHead title="Overview" sub="Where every model repair stands right now">
        {can(session, "operator") && <Btn kind="primary" onClick={() => go("repairs/new")}>New repair request</Btn>}
      </PageHead>
      <ErrorNote error={repairs.error ?? jobs.error} />
      <div className="kpis">
        <Kpi value={waiting} label="Awaiting approval" tone={waiting ? "warn" : undefined} />
        <Kpi value={activeRepairs} label="Active repairs" />
        <Kpi value={activeJobs} label="Queued or running jobs" />
        <Kpi value={failedJobs} label="Failed jobs (recent)" tone={failedJobs ? "bad" : undefined} />
        <Kpi value={strategies.data ? `${s.filter((x) => x.enabled).length}/${s.length}` : "—"} label="Strategies enabled" />
      </div>

      <p className="hint">Counts reflect the latest page of records (50) returned by the list endpoints.</p>
      <div className="card">
        <h2>Repair pipeline (recent requests)</h2>
        <div className="pipe">
          {STAGES.map((st) => <div key={st} className={st === "pending_approval" && waiting ? "hot" : ""}><b>{n(st)}</b><span>{label(st)}</span></div>)}
        </div>
      </div>

      <div className="grid2">
        <div>
          <h2>Latest repairs</h2>
          {r.length === 0 && !repairs.loading ? <Empty>No repair requests yet.</Empty> : (
            <Table head={["ID", "Type", "Status", "Guarantee"]}>
              {r.slice(0, 5).map((x) => (
                <tr key={x.id} className="click" onClick={() => go(`repairs/${x.id}`)}>
                  <td className="mono">{short(x.id)}</td><td>{x.type}</td><td><Status value={x.status} /></td><td><Guarantee value={x.guarantee} /></td>
                </tr>
              ))}
            </Table>
          )}
        </div>
        <div>
          <h2>Latest jobs</h2>
          {j.length === 0 && !jobs.loading ? <Empty>No jobs yet.</Empty> : (
            <Table head={["ID", "Type", "Status", "Updated"]}>
              {j.slice(0, 5).map((x) => (
                <tr key={x.id} className="click" onClick={() => go(`jobs/${x.id}`)}>
                  <td className="mono">{short(x.id)}</td><td>{label(x.type)}</td><td><Status value={x.status} /></td><td className="muted">{when(x.updated_at)}</td>
                </tr>
              ))}
            </Table>
          )}
        </div>
      </div>
    </>
  );
}
