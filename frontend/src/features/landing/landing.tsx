import { Icon, Logo } from "../../components/icons";

const STAGES = [
  { title: "Prepare", body: "Register a project, validate a dataset, and train a version against a fixed baseline." },
  { title: "Request", body: "Ask to forget selected samples or roll back. A drift check can also propose review." },
  { title: "Evaluate", body: "Workers produce a candidate. Lethe records utility, influence signals, and the path taken." },
  { title: "Approve", body: "A different admin reviews the evidence. Only an approved candidate becomes current." },
];

export function Landing() {
  return <div className="lp">
    <section className="lp-hero"><div className="lp-wrap">
      <nav className="lp-nav" aria-label="Site"><a href="#/" className="brand"><Logo />Lethe</a><a className="btn" href="#/login">Sign in</a></nav>
      <div className="lp-herogrid"><div>
        <p className="home-kicker">Model repair with evidence</p>
        <h1 className="lp-title">A clearer path from model risk to a reviewed result.</h1>
        <p className="lp-lede">Lethe connects training, forgetting, rollback, and drift response in one workflow. See what changed, how it was measured, and who approved the result.</p>
        <a className="btn primary lg" href="#/login">Sign in <Icon name="arrow" /></a>
      </div><div className="lp-diagram" role="img" aria-label="Model version branches into a candidate, which moves through evaluation and approval before promotion">
        <div className="lp-diagram-top"><span>Model lineage</span><span>Illustrative workflow</span></div>
        <div className="lp-version"><span className="lp-version-mark">v1</span><span><strong>Current version</strong><small>Known baseline</small></span></div>
        <div className="lp-diagram-stem" />
        <div className="lp-version proposed"><span className="lp-version-mark">v2</span><span><strong>Repair candidate</strong><small>Worker result · not current</small></span></div>
        <div className="lp-diagram-stem" />
        <div className="lp-gates"><span>Evidence compared</span><span>Different admin approves</span></div>
        <p>Only approved evidence moves the model head.</p>
      </div></div>
    </div></section>

    <section className="lp-section"><div className="lp-wrap"><div className="lp-section-head"><h2 className="lp-h2">One workflow, four clear stages.</h2><p>Each stage answers a different question so the result is understandable before action is taken.</p></div>
      <div className="lp-stage-grid">{STAGES.map((stage, i) => <div key={stage.title} className="lp-stage"><span>{String(i + 1).padStart(2, "0")}</span><h3>{stage.title}</h3><p>{stage.body}</p></div>)}</div>
    </div></section>

    <section className="lp-section alt"><div className="lp-wrap lp-explain"><div><h2 className="lp-h2">What a repair can do</h2><p>Forgetting targets the influence of selected training samples in a model version. Rollback selects a safe earlier version. Drift checks surface change for review and may propose rollback.</p></div>
      <div className="lp-explain-list"><div><strong>Forget</strong><span>Remove selected sample influence through an eligible strategy.</span></div><div><strong>Rollback</strong><span>Return to a prior compatible model version.</span></div><div><strong>Drift</strong><span>Measure a new batch and review a supported recommendation.</span></div></div>
    </div></section>

    <section className="lp-section"><div className="lp-wrap lp-explain"><div><h2 className="lp-h2">Evidence stays attached to the decision.</h2><p>Review the stored guarantee, actual strategy path, retained accuracy, comparison with a reference retrain, and residual risk. Intervals show uncertainty; no single metric proves forgetting.</p></div><div className="lp-evidence"><div><span>Utility</span><strong>Retained accuracy</strong><i className="lp-evidence-line" /></div><div><span>Effect</span><strong>Influence signals</strong><i className="lp-evidence-line short" /></div><div><span>Governance</span><strong>Separate approval</strong><i className="lp-evidence-line complete" /></div><small>Illustrative categories, not live measurements</small></div></div></section>

    <section className="lp-band"><div className="lp-wrap"><h2 className="lp-h2">Follow a model from setup to approval.</h2><p>Sign in to use the local CPU workflow.</p><a className="btn lg" href="#/login">Sign in <Icon name="arrow" /></a></div></section>
    <footer className="lp-wrap lp-foot"><span>Source data and backups are not purged. Lethe removes influence from model versions.</span><span>Membership-inference signals support review; they are not proof of removal.</span></footer>
  </div>;
}
