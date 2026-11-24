import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError, setSession } from "../../api/client";
import { Btn, ErrorNote, Field } from "../../components/ui";

export function Login() {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);

  const submit = async () => {
    setBusy(true); setError(null);
    try { setSession(await api.login(email, password)); }
    catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Sign-in failed")); setPassword(""); }
    finally { setBusy(false); }
  };

  return (
    <div className="login">
      <div className="card">
        <h1>Lethe</h1>
        <div className="sub" >Model repair control plane</div>
        <div className="field" />
        <Field label="Email"><input className="input" type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
        <Field label="Password"><input className="input" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} onKeyDown={(e) => e.key === "Enter" && void submit()} /></Field>
        <ErrorNote error={error} />
        <div className="field" />
        <Btn kind="primary" disabled={busy || !email || !password} onClick={() => void submit()}>{busy ? "Signing in…" : "Sign in"}</Btn>
      </div>
    </div>
  );
}
