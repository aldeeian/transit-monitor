"use client";

import {
  Disruption, HistoryResponse, calgaryDateTime, getJSON, plural, sentence, severity, splitByTime,
} from "@/lib/api";
import { routeName } from "@/lib/routes";
import { useMyRoutes } from "@/lib/useMyRoutes";
import { usePolledData } from "@/lib/usePolledData";
import AlertList from "@/components/AlertList";
import BarChart from "@/components/BarChart";
import RoutePlate from "@/components/RoutePlate";

const DAYS = 30;
const KIND: Record<string, string> = { new: "Posted", updated: "Changed", resolved: "Ended" };

export default function RouteView({ route }: { route: string }) {
  const id = encodeURIComponent(route);
  const { data, error } = usePolledData(
    () => getJSON<{ disruptions: Disruption[] }>(`/api/disruptions?route=${id}`), 30_000, [route]);
  const { data: history } = usePolledData(
    () => getJSON<HistoryResponse>(`/api/routes/${id}/history?days=${DAYS}`), 5 * 60_000, [route]);
  const { routes: mine, add, remove } = useMyRoutes();
  const saved = mine.includes(route);
  const { now, later } = splitByTime(data?.disruptions ?? []);
  const worst = now[0];
  const total = history?.daily.reduce((n, d) => n + d.count, 0) ?? 0;

  return (
    <main>
      <section className="routehead">
        <RoutePlate route={route} big />
        <div>
          <p className="when">{routeName(route) ?? `Route ${route}`}</p>
          <h1 className={worst ? `effect ${severity(worst.effect)}` : "effect clear"}>
            {!data ? (error ? "Can't reach the server yet" : "Checking")
              : worst ? sentence(worst.effect) + (now.length > 1 ? ` and ${plural(now.length - 1, "other alert")}` : "")
              : "No alerts now"}
          </h1>
        </div>
        <button type="button" className={saved ? "quiet" : undefined} onClick={() => (saved ? remove(route) : add(route))}>
          {saved ? "Remove from your routes" : "Add to your routes"}
        </button>
      </section>

      {now.length > 0 && <AlertList alerts={now} hideRoute={route} />}
      {later.length > 0 && (
        <section>
          <h2>Starting later</h2>
          <AlertList alerts={later} hideRoute={route} />
        </section>
      )}

      {history && (
        <section>
          <h2>{total === 0 ? `No new alerts in ${DAYS} days` : `${plural(total, "new alert")} in ${DAYS} days`}</h2>
          {total > 0 && <BarChart daily={history.daily} days={history.days} />}
          {history.events.length > 0 && (
            <details>
              <summary>What changed, and when</summary>
              <ol className="log">
                {history.events.map((e, i) => (
                  <li key={i}>
                    <span className="when">{calgaryDateTime(e.occurred_at)}</span>
                    <span><strong>{KIND[e.kind] ?? e.kind}</strong> {e.header || e.effect}</span>
                  </li>
                ))}
              </ol>
            </details>
          )}
        </section>
      )}
    </main>
  );
}
