"use client";

import { useEffect, useState, type DependencyList } from "react";

/**
 * Fetches on mount and then on a fixed interval, keeping the last good value
 * on screen if a later poll fails. Polling stops while the tab is hidden and
 * catches up the moment it is shown again: riders glance at this and put the
 * phone away. Until the first success it retries every 5s, because a sleeping
 * free-tier backend needs up to a minute to wake.
 */
export function usePolledData<T>(
  loader: () => Promise<T>,
  intervalMs: number,
  deps: DependencyList = [],
): { data: T | null; error: string | null } {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let stopped = false;
    let loaded = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const load = async () => {
      clearTimeout(timer);
      try {
        const next = await loader();
        if (stopped) return;
        loaded = true;
        setData(next);
        setError(null);
      } catch (e) {
        if (stopped) return;
        setError(e instanceof Error ? e.message : String(e));
      }
      clearTimeout(timer);
      if (!document.hidden) timer = setTimeout(load, loaded ? intervalMs : 5_000);
    };
    const onVisibility = () => {
      if (document.hidden) clearTimeout(timer);
      else load();
    };

    load();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      stopped = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  return { data, error };
}
