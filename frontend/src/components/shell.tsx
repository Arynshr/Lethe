import type { ReactNode } from "react";
import { clearSession } from "../api/client";
import type { Session } from "../api/types";
import { Icon, Logo, type IconName } from "./icons";

type NavItem = readonly [key: string, title: string, icon: IconName];
const GROUPS: readonly { title: string; items: readonly NavItem[] }[] = [
  { title: "", items: [["overview", "Overview", "overview"]] },
  { title: "Build", items: [["projects", "Projects & models", "folder"], ["data", "Data & train", "data"]] },
  { title: "Operate", items: [["models", "Model versions", "model"], ["repairs", "Repairs", "repair"], ["jobs", "Jobs", "jobs"]] },
  { title: "Govern", items: [["strategies", "Strategies", "shield"], ["audit", "Audit log", "audit"]] },
];
export const NAV_KEYS = GROUPS.flatMap((g) => g.items.map((i) => i[0]));

export function Shell({ session, section, children }: { session: Session; section: string; children: ReactNode }) {
  const group = GROUPS.find((g) => g.items.some((i) => i[0] === section));
  const item = group?.items.find((i) => i[0] === section);
  return (
    <div className="app">
      <aside className="side">
        <div className="brand"><Logo />Lethe</div>
        <nav className="nav" aria-label="Main">
          {GROUPS.map((g) => (
            <div key={g.title || "top"}>
              {g.title && <div className="nav-label">{g.title}</div>}
              {g.items.map(([k, l, ic]) => <a key={k} href={`#/${k}`} className={section === k ? "on" : ""} aria-current={section === k ? "page" : undefined}><Icon name={ic} />{l}</a>)}
            </div>
          ))}
        </nav>
        <div className="who">
          <div className="row"><span className="badge info">{session.role}</span><span className="mono">{session.user_id.slice(0, 8)}</span></div>
          <button className="btn ghost" onClick={clearSession}><Icon name="logout" />Sign out</button>
        </div>
      </aside>
      <main className="main">
        <header className="topbar"><span>{group?.title ? `${group.title} / ` : ""}<b>{item?.[1] ?? "Overview"}</b></span><span className="hint">Influence is removed from model versions; source data is not purged.</span></header>
        <div className="page">{children}</div>
      </main>
    </div>
  );
}
