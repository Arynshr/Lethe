import { useEffect, useState } from "react";
import { getSession } from "./api/client";
import { NAV_KEYS, Shell } from "./components/shell";
import { Login } from "./features/auth/login";
import { Audit } from "./features/audit/audit";
import { JobDetail, JobList } from "./features/jobs/jobs";
import { Landing } from "./features/landing/landing";
import { ModelLookup, ModelPage } from "./features/models/model-page";
import { Overview } from "./features/overview/overview";
import { NewRepair } from "./features/repairs/new-repair";
import { RepairDetail } from "./features/repairs/repair-detail";
import { RepairList } from "./features/repairs/repair-list";
import { Access } from "./features/admin/access";
import { Strategies } from "./features/strategies/strategies";
import { DataTrain, ProjectsModels } from "./features/workspace/workspace";
import { UUID } from "./lib/format";
import { useRoute } from "./lib/router";

export function App() {
  const [session, setSession] = useState(getSession);
  const [route, arg] = useRoute();
  const section = !route || route === "login" ? "overview" : route;
  useEffect(() => {
    const on = () => setSession(getSession());
    window.addEventListener("lethe:session", on);
    return () => window.removeEventListener("lethe:session", on);
  }, []);

  // Signed out: public landing only at the bare #/; any other route (incl. a deep link) shows sign-in, then resumes there.
  if (!session) return route ? <Login /> : <Landing />;
  const id = arg && UUID.test(arg) ? arg : null;

  let view;
  if (section === "repairs") view = arg === "new" ? <NewRepair /> : id ? <RepairDetail id={id} session={session} /> : <RepairList session={session} initialFilter={arg === "review" ? "review" : "all"} />;
  else if (section === "jobs") view = id ? <JobDetail id={id} session={session} /> : <JobList />;
  else if (section === "models") view = id ? <ModelPage id={id} session={session} /> : <ModelLookup />;
  else if (section === "strategies") view = <Strategies session={session} />;
  else if (section === "access") view = <Access session={session} />;
  else if (section === "projects") view = <ProjectsModels session={session} />;
  else if (section === "data") view = <DataTrain session={session} />;
  else if (section === "audit") view = <Audit />;
  else view = <Overview session={session} />;

  return <Shell session={session} section={NAV_KEYS.includes(section) ? section : "overview"}>{view}</Shell>;
}
