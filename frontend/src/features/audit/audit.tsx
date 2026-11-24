import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { AuditRow } from "../../api/types";
import { Btn, Empty, ErrorNote, PageHead, Table } from "../../components/ui";
import { short, when } from "../../lib/format";
import { useQuery } from "../../lib/use-query";

export function Audit() {
  const first = useQuery(() => api.audit(), []);
  const [more, setMore] = useState<AuditRow[]>([]);
  const [cursor, setCursor] = useState<string | undefined>();
  const [error, setError] = useState<ApiError | null>(null);
  const next = cursor ?? first.data?.next_cursor;
  const rows = [...(first.data?.items ?? []), ...more];

  const load = async () => {
    if (!next) return;
    try { const p = await api.audit(next); setMore((m) => [...m, ...p.items]); setCursor(p.next_cursor || ""); }
    catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Load failed")); }
  };

  return (
    <>
      <PageHead title="Audit log" sub="Append-only record of state changes" />
      <ErrorNote error={first.error ?? error} />
      {rows.length === 0 && !first.loading ? <Empty>No entries.</Empty> : (
        <Table head={["Time", "Action", "Resource", "Actor"]}>
          {rows.map((r) => (
            <tr key={r.id}>
              <td className="muted">{when(r.created_at)}</td><td className="mono">{r.action}</td>
              <td className="mono muted">{r.resource_type} {short(r.resource_id)}</td><td className="mono muted">{short(r.actor_id)}</td>
            </tr>
          ))}
        </Table>
      )}
      {next && <div className="field" />}
      {next && <Btn onClick={() => void load()}>Load more</Btn>}
    </>
  );
}
