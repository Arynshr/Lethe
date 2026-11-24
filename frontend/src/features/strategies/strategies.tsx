import { useState } from "react";
import { hardwareLabel } from "../../lib/hardware";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { Session } from "../../api/types";
import { Confirm, Empty, ErrorNote, PageHead, Status, Table } from "../../components/ui";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function Strategies({ session }: { session: Session }) {
  const q = useQuery(() => api.strategies(), []);
  const [error, setError] = useState<ApiError | null>(null);
  const toggle = async (id: string, enable: boolean) => {
    setError(null);
    try { await api.setStrategy(id, enable); q.reload(); } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Update failed")); }
  };
  const rows = q.data?.items ?? [];
  return (
    <>
      <PageHead title="Strategies" sub="New strategy versions register disabled until an admin enables them" />
      <ErrorNote error={q.error} /><ErrorNote error={error} />
      {rows.length === 0 && !q.loading ? <Empty>No strategies registered.</Empty> : (
        <Table head={["Name", "Version", "API", "Exact (declared)", "Hardware", "State", ""]}>
          {rows.map((s) => (
            <tr key={s.id}>
              <td>{s.name}</td><td className="mono">{s.version}</td><td className="mono muted">{s.api_version}</td>
              <td>{s.exact_unlearning ? "yes" : "no"}</td><td>{hardwareLabel(s.min_hardware)}</td>
              <td><Status value={s.enabled ? "enabled" : "disabled"} /></td>
              <td>{can(session, "admin") && <Confirm onConfirm={() => void toggle(s.id, !s.enabled)}>{s.enabled ? "Disable" : "Enable"}</Confirm>}</td>
            </tr>
          ))}
        </Table>
      )}
    </>
  );
}
