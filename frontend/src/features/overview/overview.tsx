import { api } from "../../api/endpoints";
import type { Session } from "../../api/types";
import { ActivityChart } from "../../components/charts";
import { Empty, ErrorNote, Status } from "../../components/ui";
import { label, when } from "../../lib/format";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function Overview({ session }: { session: Session }) {
  const summary = useQuery(() => api.overview(), [], 10000);
  const repairs = useQuery(() => api.repairs(), [], 10000);
  const latest = repairs.data?.items.slice(0, 5) ?? [];
  const data = summary.data;
  return <div className="home">
    <section className="home-hero" aria-labelledby="home-title">
      <div><p className="home-kicker">Your model workflow</p><h1 id="home-title">Every change has a reason. Every result has evidence.</h1>
        <p>Prepare a model, watch the work, and review the outcome before a candidate becomes current.</p>
        {can(session, "operator") && <a className="btn primary" href="#/repairs/new">Request a repair</a>}
      </div>
      <div className="lineage-illustration" role="img" aria-label="Illustrative workflow: a model version branches into a candidate, passes evaluation and human review, then becomes current">
        <small className="lineage-caption">Illustrative workflow</small>
        <div className="lineage-node"><span>Current model</span><b>v1</b></div><div className="lineage-connector" />
        <div className="lineage-node candidate"><span>Candidate</span><b>v2</b></div><div className="lineage-connector" />
        <div className="lineage-node gate"><span>Evaluate & review</span><b>✓</b></div>
      </div>
    </section>

    <ErrorNote error={summary.error ?? repairs.error} />
    <section aria-labelledby="home-paths"><div className="section-heading"><h2 id="home-paths">Choose your next step</h2><p>Follow the lifecycle from preparation to a reviewed result.</p></div>
      <div className="path-grid">
        <a href="#/data" className="path"><span className="path-index">01</span><strong>Prepare data</strong><span>Upload, validate, and train a version.</span></a>
        <a href="#/jobs" className="path"><span className="path-index">02</span><strong>Monitor jobs</strong><span>See what workers are running and what needs attention.</span></a>
        <a href="#/repairs" className="path"><span className="path-index">03</span><strong>Review repairs</strong><span>Compare outcomes before approval.</span></a>
      </div>
    </section>

    <section className="home-summary" aria-labelledby="home-status"><div className="section-heading"><h2 id="home-status">Where work stands</h2><p>Current repair states across the workspace, updated {data ? when(data.as_of) : "when loaded"}.</p></div>
      {summary.loading && !data ? <p role="status">Loading workspace status…</p> : data && <div className="summary-grid">
        <div className="summary-metric attention"><b>{data.awaiting_approval}</b><span>awaiting review</span><small>A different admin makes the final decision.</small></div>
        <div className="summary-metric"><b>{data.in_progress}</b><span>in progress</span><small>Includes queued, running, and evaluating repairs.</small></div>
        <div className="summary-metric"><b>{data.recent_failed}</b><span>recent requests now failed</span><small>Failed or infeasible requests opened in the last 30 days.</small></div>
      </div>}
      {data?.awaiting_approval ? <p className="status-prompt">{data.awaiting_approval} awaiting review · <a href="#/repairs/review">Open review queue</a></p> : null}
    </section>

    <div className="home-lower"><section aria-labelledby="activity-title"><div className="section-heading"><h2 id="activity-title">Requests opened</h2><p>Last 30 days · UTC. Activity shows when requests began, not when they completed.</p></div>{data && <ActivityChart days={data.activity} />}</section>
      <section aria-labelledby="recent-title"><div className="section-heading"><h2 id="recent-title">Recent repairs</h2><a href="#/repairs">View all</a></div>
        {repairs.loading && !repairs.data ? <p role="status">Loading recent repairs…</p> : latest.length === 0 ? <Empty>There are no repair requests yet. Start from a current model when you need to forget samples or roll back.</Empty> : <ul className="recent-list">{latest.map((r) => <li key={r.id}><a href={`#/repairs/${r.id}`}><span><strong>{label(r.type)} request</strong><small>{when(r.created_at)}</small></span><Status value={r.status} /></a></li>)}</ul>}
      </section></div>
  </div>;
}
