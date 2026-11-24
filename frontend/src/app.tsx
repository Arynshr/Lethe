import { useEffect, useState } from "react";
import { getSession } from "./api/client";
import { Shell } from "./components/shell";
import { Login } from "./features/auth/login";
import { Audit } from "./features/audit/audit";
import { JobDetail, JobList } from "./features/jobs/jobs";
import { ModelLookup, ModelPage } from "./features/models/model-page";
import { NewRepair } from "./features/repairs/new-repair";
import { RepairDetail } from "./features/repairs/repair-detail";
import { RepairList } from "./features/repairs/repair-list";
import { Strategies } from "./features/strategies/strategies";
import { DataTrain, ProjectsModels } from "./features/workspace/workspace";
import { UUID } from "./lib/format";
import { useRoute } from "./lib/router";

export function App() {
  const [session, setSession] = useState(getSession);
  const [section = "repairs", arg] = useRoute();
  useEffect(() => {
    const on = () => setSession(getSession());
    window.addEventListener("lethe:session", on);
    return () => window.removeEventListener("lethe:session", on);
  }, []);

  if (!session) return <Login />;
  const id = arg && UUID.test(arg) ? arg : null;

  let view;
  if (section === "repairs") view = arg === "new" ? <NewRepair /> : id ? <RepairDetail id={id} session={session} /> : <RepairList session={session} />;
  else if (section === "jobs") view = id ? <JobDetail id={id} session={session} /> : <JobList />;
  else if (section === "models") view = id ? <ModelPage id={id} session={session} /> : <ModelLookup />;
  else if (section === "strategies") view = <Strategies session={session} />;
  else if (section === "projects") view = <ProjectsModels session={session} />;
  else if (section === "data") view = <DataTrain session={session} />;
  else if (section === "audit") view = <Audit />;
  else view = <RepairList session={session} />;

  return <Shell session={session} section={section}>{view}</Shell>;
}
