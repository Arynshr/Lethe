import { useEffect, useState } from "react";
import { api } from "../../api/endpoints";
import type { Session } from "../../api/types";
import { Btn, Empty, ErrorNote, Guarantee, PageHead, Status } from "../../components/ui";
import { label, short, when } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function RepairList({ session, initialFilter = "all" }: { session: Session; initialFilter?: "all" | "review" }) {
  const [cursor, setCursor] = useState("");
  const [filter, setFilter] = useState<"all" | "review">(initialFilter);
  useEffect(() => { setCursor(""); setFilter(initialFilter); }, [initialFilter]);
  const q = useQuery(() => api.repairs(cursor, filter === "review" ? "pending_approval" : undefined), [cursor, filter], 5000);
  const rows = q.data?.items ?? [];
  const shown = filter === "review" ? rows.filter((r) => r.status === "pending_approval") : rows;
  return <>
    <PageHead title="Repairs" sub="Follow a request from candidate to reviewed result">
      {can(session, "operator") && <Btn kind="primary" onClick={() => go("repairs/new")}>New request</Btn>}
    </PageHead>
    <ErrorNote error={q.error} />
    <div className="queue-intro"><h2>Recent requests</h2><p>Each request records its status, guarantee, and the path actually taken. Open one to review evidence and next actions.</p></div>
    <div className="queue-filters" aria-label="Filter recent requests"><button type="button" aria-pressed={filter === "all"} onClick={() => { setCursor(""); setFilter("all"); go("repairs"); }}>All recent</button><button type="button" aria-pressed={filter === "review"} onClick={() => { setCursor(""); setFilter("review"); go("repairs/review"); }}>Awaiting review</button></div>
    {q.loading && !q.data ? <p role="status">Loading repairs…</p> : !q.error && (shown.length === 0 ? <Empty>{filter === "review" ? "No requests awaiting review." : "No repair requests yet. Start from a current model to forget samples or roll back."}</Empty> :
      <ul className="repair-queue">{shown.map((r) => <li key={r.id}><a href={`#/repairs/${r.id}`}><span className="repair-queue-main"><strong>{label(r.type)} request</strong><small>{short(r.id)} · opened {when(r.created_at)}</small></span><span className="repair-queue-meta"><Status value={r.status} /><Guarantee value={r.guarantee} /></span></a></li>)}</ul>)}
    {q.data?.next_cursor && <Btn onClick={() => setCursor(q.data!.next_cursor ?? "")}>Next page</Btn>}
  </>;
}
