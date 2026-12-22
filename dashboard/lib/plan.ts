import { API_BASE, TZ } from "@/lib/api";
import type { Trip } from "@/lib/useTrips";

export type Ride = {
  route: string; headsign: string; from: string; from_id: string; to: string;
  depart: string; arrive: string; stops: number; live: boolean; late_min: number; change_walk_min: number;
};
export type Journey = {
  leave_at: string; arrive_at: string; walk_min: number; end_walk_min: number; rides: Ride[];
};
export type Problem = {
  route: string; kind: "closed" | "no_service" | "cancelled" | "late"; stop?: string; min?: number; alert?: string;
};
export type Plan = {
  live: boolean; best: Journey | null; backup: Journey | null; later: Journey | null;
  problem: Problem | null; walk_min: number;
};

/** A plan, or a plain reason there isn't one. Throws only when a retry could help. */
export async function fetchPlan(t: Trip): Promise<{ plan: Plan } | { reason: string }> {
  const res = await fetch(`${API_BASE}/api/plan`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      from: { lat: t.from.lat, lon: t.from.lon }, to: { lat: t.to.lat, lon: t.to.lon },
      walk_min: t.walk, arrive_by: t.arriveBy,
    }),
  });
  if (res.ok) return { plan: (await res.json()) as Plan };
  const body: { error?: string } = await res.json().catch(() => ({}));
  if (res.status >= 500) throw new Error(body.error ?? `HTTP ${res.status}`);
  return { reason: body.error ?? "Something went wrong with this trip." };
}

const time = new Intl.DateTimeFormat("en-CA", { timeZone: TZ, hour: "numeric", minute: "2-digit" });
const day = new Intl.DateTimeFormat("en-CA", { timeZone: TZ, weekday: "long" });

export const clock = (iso: string) => time.format(new Date(iso));

/** "" when the time is today in Calgary, otherwise the weekday. */
export function dayNote(iso: string): string {
  const d = day.format(new Date(iso));
  return d === day.format(new Date()) ? "" : d;
}

/** Why the trip shown isn't the one the timetable would suggest. */
export function problemText(p: Problem): string {
  const what = {
    closed: `isn't stopping at ${p.stop}`,
    no_service: "isn't running",
    cancelled: "has been cancelled",
    late: `is running ${p.min} min late`,
  }[p.kind];
  return `Route ${p.route} is normally the best way, but it ${what}.`;
}
