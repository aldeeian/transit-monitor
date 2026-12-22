export const API_BASE =
  process.env.NEXT_PUBLIC_API_URL ?? "http://127.0.0.1:8080";

export type Disruption = {
  id: string;
  header: string;
  description: string;
  cause: string;
  effect: string;
  routes: string[];
  stops: string[];
  starts_at: string | null;
  ends_at: string | null;
  first_seen_at: string;
  last_seen_at: string;
  resolved_at: string | null;
};

export type RouteSummary = {
  route: string;
  active_now: number;
  new_in_range: number;
};

export type HealthView = {
  ok: boolean;
  last_poll_at: string | null;
  last_success_at: string | null;
  feed_timestamp: string | null;
  active_alerts: number;
  consecutive_failures: number;
};

// day is a YYYY-MM-DD string Calgary calendar day.
export type DayCount = { day: string; count: number };

export type HistoryEvent = {
  alert_id: string;
  kind: string;
  header: string;
  effect: string;
  occurred_at: string;
};

export type HistoryResponse = {
  route: string;
  days: number;
  daily: DayCount[];
  events: HistoryEvent[];
};

export async function getJSON<T>(path: string): Promise<T> {
  let res: Response;
  try {
    res = await fetch(`${API_BASE}${path}`, { cache: "no-cache" });
  } catch {
    throw new Error(`${path}: api unreachable`);
  }
  const text = await res.text();
  if (!res.ok && res.status !== 503) {
    // 503 from /api/health still carries a JSON body we want to render.
    throw new Error(`${path}: HTTP ${res.status}${errorDetail(text)}`);
  }
  try {
    return JSON.parse(text) as T;
  } catch {
    throw new Error(`${path}: response was not JSON (HTTP ${res.status})`);
  }
}

/** Pulls the API's {"error": "..."} message out of a body, if there is one. */
function errorDetail(body: string): string {
  try {
    const parsed = JSON.parse(body);
    if (parsed && typeof parsed.error === "string") return ` — ${parsed.error}`;
  } catch {
    // non-JSON error bodies (proxy pages, timeouts) carry no useful detail
  }
  return "";
}

export type Severity = "stop" | "slow" | "change";

/** How badly an alert affects a trip; drives order and color, never alone. */
export function severity(effect: string): Severity {
  if (effect.includes("no service")) return "stop";
  if (effect.includes("delay") || effect.includes("reduced")) return "slow";
  return "change";
}

const rank: Record<Severity, number> = { stop: 0, slow: 1, change: 2 };

/** Worst first; within a level, the most recently started first. */
export function byImpact(a: Disruption, b: Disruption): number {
  return (
    rank[severity(a.effect)] - rank[severity(b.effect)] ||
    (b.starts_at ?? b.first_seen_at).localeCompare(a.starts_at ?? a.first_seen_at)
  );
}

export function isUpcoming(d: Disruption): boolean {
  return d.starts_at !== null && new Date(d.starts_at).getTime() > Date.now();
}

/** Splits alerts into ones in effect now and ones that start later. */
export function splitByTime(list: Disruption[]) {
  const now = list.filter((d) => !isUpcoming(d)).sort(byImpact);
  const later = list
    .filter(isUpcoming)
    .sort((a, b) => a.starts_at!.localeCompare(b.starts_at!));
  return { now, later };
}

export function sentence(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

export function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

// Every date is shown in Calgary time, wherever the reader is. Alberta stopped
// changing clocks in 2026 and stays at UTC-6; phones that haven't been updated
// still think "America/Edmonton" is an hour behind that in winter, so the
// offset is named directly. (POSIX signs are reversed: GMT+6 means UTC-6.)
export const TZ = "Etc/GMT+6";

const dateTime = new Intl.DateTimeFormat("en-CA", {
  timeZone: TZ, weekday: "short", month: "short", day: "numeric",
  hour: "numeric", minute: "2-digit",
});
const dayOnly = new Intl.DateTimeFormat("en-CA", {
  timeZone: TZ, month: "short", day: "numeric",
});
const isoDay = new Intl.DateTimeFormat("en-CA", {
  timeZone: TZ, year: "numeric", month: "2-digit", day: "2-digit",
});

const YEAR = 365 * 86400_000;

/** "Starts Fri, Oct 2, 7:00 p.m., until ..." for one alert. */
export function whenText(d: Disruption): string {
  const parts: string[] = [];
  if (isUpcoming(d)) parts.push(`Starts ${dateTime.format(new Date(d.starts_at!))}`);
  if (d.ends_at) {
    const end = new Date(d.ends_at);
    // The city uses far-off end dates to mean "until further notice".
    if (end.getTime() - Date.now() < YEAR) parts.push(`until ${dateTime.format(end)}`);
    else parts.push("until further notice");
  } else parts.push("no end date given");
  return sentence(parts.join(", "));
}

export function calgaryDateTime(iso: string): string {
  return dateTime.format(new Date(iso));
}

/** The last n Calgary calendar days, oldest first. */
export function lastDays(n: number): { key: string; label: string }[] {
  // Noon UTC on the Calgary date keeps day arithmetic clear of DST shifts.
  const today = new Date(`${isoDay.format(new Date())}T18:00:00Z`).getTime();
  return Array.from({ length: n }, (_, i) => {
    const d = new Date(today - (n - 1 - i) * 86400_000);
    return { key: isoDay.format(d), label: dayOnly.format(d) };
  });
}

export function ago(iso: string | null): string {
  if (!iso) return "never";
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return `${plural(Math.floor(s / 86400), "day")} ago`;
}
