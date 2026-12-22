"use client";

import { useState } from "react";
import { API_BASE } from "@/lib/api";
import { parseRoute } from "@/lib/routes";

type Result = { kind: "idle" | "busy" } | { kind: "ok" | "err"; detail: string };

export default function SubscribeForm({ initial = "" }: { initial?: string }) {
  const [email, setEmail] = useState("");
  const [routes, setRoutes] = useState(initial);
  const [result, setResult] = useState<Result>({ kind: "idle" });

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const parsed = routes.split(",").map((r) => r.trim()).filter(Boolean).map(parseRoute);
    if (parsed.length === 0 || parsed.includes(null)) {
      setResult({ kind: "err", detail: "Enter route numbers separated by commas, like 3, 90, 201." });
      return;
    }
    setResult({ kind: "busy" });
    let res: Response;
    try {
      res = await fetch(`${API_BASE}/api/subscribe`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, routes: parsed }),
      });
    } catch {
      setResult({ kind: "err", detail: "Can't reach the server. Try again in a minute." });
      return;
    }
    // A gateway can answer with HTML, so the body may not be JSON.
    const body: { error?: string; detail?: string } = await res.json().catch(() => ({}));
    setResult(res.ok
      ? { kind: "ok", detail: body.detail ?? "Check your email to confirm." }
      : { kind: "err", detail: body.error ?? `Something went wrong (HTTP ${res.status}). Try again in a minute.` });
  };

  return (
    <form onSubmit={submit} className="subscribe">
      <div>
        <label htmlFor="sub-routes">Routes</label>
        <input id="sub-routes" required value={routes} onChange={(e) => setRoutes(e.target.value)} placeholder="3, 90, 201" />
      </div>
      <div>
        <label htmlFor="sub-email">Email</label>
        <input id="sub-email" type="email" required autoComplete="email" value={email}
          onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
      </div>
      <button type="submit" disabled={result.kind === "busy"}>
        {result.kind === "busy" ? "Sending" : "Email me"}
      </button>
      <p className={result.kind === "err" ? "err" : "ok"} role="status">
        {"detail" in result ? result.detail : ""}
      </p>
      <p className="when">
        Your address is only used for these alerts, and it is deleted when you unsubscribe.
      </p>
    </form>
  );
}
