import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError, setSession } from "../../api/client";
import { Btn, ErrorNote, Field } from "../../components/ui";
import { Icon, Logo } from "../../components/icons";
import { go } from "../../lib/router";

export function Login() {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);

  const submit = async () => {
    setBusy(true); setError(null);
    try { setSession(await api.login(email, password)); if (window.location.hash === "#/login") go("overview"); }
    catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Sign-in failed")); setPassword(""); }
    finally { setBusy(false); }
  };

  return (
    <div className="login">
      <aside className="login-brand">
        <a href="#/" className="brand"><Logo />Lethe</a>
        <div>
          <div className="login-pitch">Move any model to a <em>safer state</em>, with evidence.</div>
          <ul className="login-points">
            <li><Icon name="check" />Every result carries its stored guarantee</li>
            <li><Icon name="users" />A different admin approves every promotion</li>
            <li><Icon name="audit" />Append-only audit of every state change</li>
          </ul>
        </div>
        <span className="hint">Source data and backups are not purged by a repair.</span>
      </aside>
      <section className="login-form">
        <div className="login-card">
          <h1>Sign in to Lethe</h1>
          <div className="sub">Model repair control plane</div>
          <div className="field" />
          <Field label="Email"><input className="input" type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
          <Field label="Password"><input className="input" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} onKeyDown={(e) => e.key === "Enter" && void submit()} /></Field>
          <ErrorNote error={error} />
          <div className="row">
            <Btn kind="primary" disabled={busy || !email || !password} onClick={() => void submit()}>{busy ? "Signing in…" : "Sign in"}</Btn>
            <a className="btn ghost" href="#/">Back</a>
          </div>
        </div>
      </section>
    </div>
  );
}
