"use client";

import { useEffect, useState } from "react";
import { HealthView, ago, getJSON } from "@/lib/api";
import { usePolledData } from "@/lib/usePolledData";

/** Says how old the data is, and says so loudly when it can't be trusted. */
export default function Freshness() {
  const { data, error } = usePolledData(() => getJSON<HealthView>("/api/health"), 60_000);
  const [, tick] = useState(0);
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 20_000);
    return () => clearInterval(t);
  }, []);

  if (!data) {
    return (
      <p className="fresh" role="status">
        {error ? "Waking up the server. This can take a minute." : "Checking for updates"}
      </p>
    );
  }
  if (error || !data.ok) {
    return (
      <p className="fresh warn" role="status">
        Not updating. Last checked {ago(data.last_success_at)}, so this may be out of date.
      </p>
    );
  }
  return <p className="fresh" role="status">Checked {ago(data.last_success_at)}</p>;
}
