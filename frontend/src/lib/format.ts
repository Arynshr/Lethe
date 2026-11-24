export const short = (id: string | null | undefined) => (id ? id.slice(0, 8) : "—");
export const when = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
export const label = (s: string) => s.replace(/_/g, " ");
export const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
