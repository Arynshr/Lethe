import type { ReactNode } from "react";
import { clearSession } from "../api/client";
import type { Session } from "../api/types";

const NAV = [
  ["repairs", "Repairs"], ["jobs", "Jobs"], ["models", "Models"], ["strategies", "Strategies"], ["audit", "Audit log"],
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
          <div>Signed in as <b>{session.role}</b></div>
          <button className="btn ghost" onClick={clearSession}>Sign out</button>
        </div>
      </aside>
      <main className="main"><div className="page">{children}</div></main>
    </div>
  );
}
