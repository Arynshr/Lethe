import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError } from "../api/client";

export interface Query<T> { data: T | null; error: ApiError | null; loading: boolean; reload: () => void }

/** Single server-state hook. `refreshMs` polls only while mounted. */
export function useQuery<T>(fn: () => Promise<T>, deps: unknown[], refreshMs?: number): Query<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<ApiError | null>(null);
  const [loading, setLoading] = useState(true);
  const [tick, setTick] = useState(0);
  const run = useCallback(fn, deps);
  const lastRun = useRef(run);
  useEffect(() => {
    let live = true;
    if (lastRun.current !== run) {
      lastRun.current = run;
      setData(null);
      setError(null);
      setLoading(true);
    }
    run().then((d) => { if (live) { setData(d); setError(null); } })
      .catch((e: unknown) => { if (live) setError(e instanceof ApiError ? e : new ApiError("error", "Unexpected error")); })
      .finally(() => { if (live) setLoading(false); });
    return () => { live = false; };
  }, [run, tick]);
  useEffect(() => {
    if (!refreshMs) return;
    const t = setInterval(() => setTick((n) => n + 1), refreshMs);
    return () => clearInterval(t);
  }, [refreshMs]);
  return { data, error, loading, reload: () => setTick((n) => n + 1) };
}
