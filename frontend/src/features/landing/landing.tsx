import { Icon, Logo, type IconName } from "../../components/icons";
import { Guarantee, Status, StatusTrack } from "../../components/ui";
import { EXTERNAL_HARDWARE_LABEL } from "../../lib/hardware";

const TRIGGERS: { icon: IconName; title: string; body: string }[] = [
  { icon: "forget", title: "Forget", body: "Remove the influence of specific samples from a model version. Counts are recorded; sample IDs are never stored in the database or logs." },
  { icon: "rollback", title: "Rollback", body: "Re-point to a prior version, only when its forget sequence still matches the dataset head. Anything unclear is denied." },
  { icon: "drift", title: "Drift", body: "Unlabelled batches are checked on a worker. A signal creates a review request owned by the system identity, never an implicit forget." },
];
const STEPS: [string, string][] = [
  ["Train or import", "Bounded CPU training from an installed template, or a compatible safetensors import."],
  ["Baseline", "Frozen evaluation splits and profile fix the numbers every candidate is compared to."],
  ["Trigger", "Forget, rollback or drift enters one pipeline, not three."],
  ["Candidate", "The server picks eligible strategies and builds the job from database rows."],
  ["Evaluate", "Forget, retain and holdout accuracy plus membership-inference advantage, a weak signal."],
  ["Approve", "A human admin who did not make the request reviews the evidence."],
  ["Promote", "Lineage is revalidated and the version becomes current in one transaction."],
  ["Audit", "Each step is written to an append-only trail."],
];
const GOVERN: { icon: IconName; title: string; body: string }[] = [
  { icon: "users", title: "Separation of duties", body: "Self-approval is rejected in the handler and by a database constraint, each tested on its own." },
  { icon: "lock", title: "Fail closed", body: "Unknown strategy, field, version or policy input denies the request. Nothing is applied partially." },
  { icon: "audit", title: "Evidence first", body: "Approvers see the stored guarantee, path taken, thresholds and attempt history before deciding." },
];

export function Landing() {
  return (
    <div className="lp">
      <section className="lp-hero">
        <div className="lp-wrap">
          <nav className="lp-nav" aria-label="Site">
            <a href="#/" className="brand"><Logo />Lethe</a>
            <a className="btn" href="#/login">Sign in</a>
          </nav>
          <div className="lp-herogrid">
            <div>
              <div className="eyebrow"><Icon name="repair" />Model repair and unlearning</div>
              <h1 className="lp-title">Move any model to a <em>safer state</em>.</h1>
              <p className="lp-lede">Lethe turns forgetting, rollback and drift response into one reviewed workflow: execute on workers, evaluate against a frozen baseline, approve with a second admin, promote with a full audit trail.</p>
              <div className="lp-cta">
                <a className="btn primary lg" href="#/login">Sign in <Icon name="arrow" /></a>
                <a className="btn lg" href="#/login">Open the console</a>
              </div>
            </div>
            <div>
              <div className="mock" role="img" aria-label="Illustrative repair review screen">
                <div className="mock-head"><span className="mono">forget · 3f9a21c0</span><Status value="pending_approval" /></div>
                <StatusTrack status="pending_approval" />
                <div className="mock-row"><span>Guarantee</span><span className="muted">Path: affected shards retrained</span><Guarantee value="exact" /></div>
                <div className="mock-row"><span>Forget-set accuracy</span><div className="bar low"><i className="w55" /></div><span className="mono">91.2 → 54.8%</span></div>
                <div className="mock-row"><span>Retain-set accuracy</span><div className="bar"><i className="w92" /></div><span className="mono">93.0 → 92.7%</span></div>
                <div className="mock-row"><span>Approval</span><span className="muted">Requires a different admin</span><span className="badge warn">Waiting</span></div>
              </div>
              <div className="mock-note">Illustrative example, not live data</div>
            </div>
          </div>
        </div>
      </section>

      <section className="lp-section">
        <div className="lp-wrap">
          <h2 className="lp-h2">Three triggers. One pipeline.</h2>
          <p className="lp-sub">Each event is classified before any action is chosen, so a metric dip never turns into a forget request.</p>
          <div className="lp-grid3">
            {TRIGGERS.map((t) => <div className="lp-card" key={t.title}><div className="lp-ico"><Icon name={t.icon} size={22} /></div><h3>{t.title}</h3><p>{t.body}</p></div>)}
          </div>
        </div>
      </section>

      <section className="lp-section alt">
        <div className="lp-wrap">
          <h2 className="lp-h2">From baseline to promotion.</h2>
          <p className="lp-sub">The control plane never loads a model or reads a dataset row. Workers pull jobs, and results are fenced and validated.</p>
          <ol className="lp-steps">{STEPS.map(([t, d]) => <li key={t}><b>{t}</b><span>{d}</span></li>)}</ol>
        </div>
      </section>

      <section className="lp-section">
        <div className="lp-wrap">
          <h2 className="lp-h2">Guarantees stay honest.</h2>
          <p className="lp-sub">The guarantee is derived on the server from the stored strategy manifest and the path actually taken. It is never inferred, upgraded or supplied by a worker.</p>
          <div className="lp-grid2">
            <div className="lp-card"><Guarantee value="exact" /><h3>Exact path</h3><p>Only a declared exact path qualifies, such as SISA retraining every affected shard on exclusion-filtered data.</p></div>
            <div className="lp-card"><Guarantee value="approximate" /><h3>Approximate path</h3><p>Fast CPU alternatives carry a visible badge on the approval screen and can never satisfy a request that requires exact.</p></div>
          </div>
        </div>
      </section>

      <section className="lp-section alt">
        <div className="lp-wrap">
          <h2 className="lp-h2">Built for review.</h2>
          <p className="lp-sub">Roles are viewer, operator and admin, enforced by the server on every route.</p>
          <div className="lp-grid3">
            {GOVERN.map((g) => <div className="lp-card" key={g.title}><div className="lp-ico"><Icon name={g.icon} size={22} /></div><h3>{g.title}</h3><p>{g.body}</p></div>)}
          </div>
        </div>
      </section>

      <section className="lp-section">
        <div className="lp-wrap">
          <h2 className="lp-h2">CPU first, GPU ready.</h2>
          <p className="lp-sub">Everything below runs on one CPU machine. Work that needs a GPU is shown as unavailable and is never queued locally.</p>
          <div className="lp-grid2">
            <div className="lp-card"><div className="lp-ico"><Icon name="jobs" size={22} /></div><h3>Runs locally</h3>
              <ul className="lp-list">{["SISA exact unlearning", "Gradient reversal and diagonal-Fisher forgetting (approximate)", "Bounded initial training of logistic and softmax templates", "Evaluation and drift checks"].map((x) => <li key={x}><Icon name="check" />{x}</li>)}</ul></div>
            <div className="lp-card"><div className="lp-ico"><Icon name="bolt" size={22} /></div><h3>{EXTERNAL_HARDWARE_LABEL}</h3>
              <ul className="lp-list gpu">{["Fine-tuning", "Full retraining"].map((x) => <li key={x}><Icon name="lock" />{x}</li>)}</ul></div>
          </div>
        </div>
      </section>

      <section className="lp-band">
        <div className="lp-wrap">
          <h2 className="lp-h2">See a repair end to end.</h2>
          <p>Sign in to run the supported lifecycle with a real worker.</p>
          <a className="btn lg" href="#/login">Sign in <Icon name="arrow" /></a>
        </div>
      </section>

      <footer className="lp-wrap lp-foot">
        <span>Lethe removes influence from model versions and records the stored guarantee. Source data and backups are not purged.</span>
        <span>Membership-inference evaluation is a weak signal, not proof.</span>
      </footer>
    </div>
  );
}
