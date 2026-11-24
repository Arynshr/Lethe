import type { ReactNode } from "react";
import { clearSession } from "../api/client";
import type { Session } from "../api/types";

const NAV = [
  ["projects", "Projects & models"], ["data", "Data & train"], ["models", "Model versions"], ["repairs", "Repairs"], ["jobs", "Jobs"], ["strategies", "Strategies"], ["audit", "Audit log"],
] as const;

export function Shell({ session, section, children }: { session: Session; section: string; children: ReactNode }) {
  return (
    <div className="app">
      <aside className="side">
        <div className="brand">Lethe</div>
        <nav className="nav">
          {NAV.map(([k, l]) => <a key={k} href={`#/${k}`} className={section === k ? "on" : ""}>{l}</a>)}
        </nav>
        <div className="who">
          <div className="mono">{session.user_id.slice(0, 8)}</div><div>Role <b>{session.role}</b></div>
          <button className="btn ghost" onClick={clearSession}>Sign out</button>
        </div>
      </aside>
      <main className="main"><div className="page">{children}</div></main>
    </div>
  );
}
