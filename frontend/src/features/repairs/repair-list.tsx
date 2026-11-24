import { api } from "../../api/endpoints";
import type { Session } from "../../api/types";
import { Btn, Empty, ErrorNote, Guarantee, PageHead, Status, Table } from "../../components/ui";
import { short, when } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function RepairList({ session }: { session: Session }) {
  const q = useQuery(() => api.repairs(), [], 5000);
  const rows = q.data?.items ?? [];
  const waiting = rows.filter((r) => r.status === "pending_approval").length;
  return (
    <>
      <PageHead title="Repairs" sub={waiting ? `${waiting} awaiting approval` : "Forget, rollback and drift requests"}>
        {can(session, "operator") && <Btn kind="primary" onClick={() => go("repairs/new")}>New request</Btn>}
      </PageHead>
      <ErrorNote error={q.error} />
      {!q.error && (rows.length === 0 && !q.loading ? <Empty>No repair requests yet.</Empty> : (
        <Table head={["ID", "Type", "Status", "Guarantee", "Path", "Created"]}>
          {rows.map((r) => (
            <tr key={r.id} className="click" onClick={() => go(`repairs/${r.id}`)}>
              <td className="mono">{short(r.id)}</td>
              <td>{r.type}</td>
              <td><Status value={r.status} /></td>
              <td><Guarantee value={r.guarantee} /></td>
              <td className="mono muted">{r.path_taken ?? "—"}</td>
              <td className="muted">{when(r.created_at)}</td>
            </tr>
          ))}
        </Table>
      ))}
    </>
  );
}
