"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import {
  Disruption, RouteSummary, getJSON, plural, sentence, severity, splitByTime,
} from "@/lib/api";
import { parseRoute, routeName } from "@/lib/routes";
import { useMyRoutes } from "@/lib/useMyRoutes";
import { usePolledData } from "@/lib/usePolledData";
import AlertList from "@/components/AlertList";
import RoutePlate from "@/components/RoutePlate";
import SubscribeForm from "@/components/SubscribeForm";
import TripPlanner from "@/components/TripPlanner";

export default function Home() {
  const { data, error } = usePolledData(
    () => getJSON<{ disruptions: Disruption[] }>("/api/disruptions"), 30_000);
  const seen = usePolledData(
    () => getJSON<{ routes: RouteSummary[] }>("/api/routes?days=90"), 30 * 60_000);
  const { routes: mine, add, remove } = useMyRoutes();
  const [input, setInput] = useState("");
  const [inputError, setInputError] = useState("");
  const [filter, setFilter] = useState("");

  const alerts = data?.disruptions;
  const { now, later } = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const route = parseRoute(q);
    const list = (alerts ?? []).filter(
      (d) => !q || (route
        ? d.routes.includes(route)
        : `${d.header} ${d.description} ${d.effect}`.toLowerCase().includes(q)));
    return splitByTime(list);
  }, [alerts, filter]);

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const parsed = input.split(",").map((s) => s.trim()).filter(Boolean).map(parseRoute);
    if (parsed.length === 0 || parsed.includes(null)) {
      setInputError("Enter a route number like 3, or a line like Red Line.");
      return;
    }
    parsed.forEach((r) => add(r!));
    setInput("");
    setInputError("");
  };

  return (
    <main>
      <TripPlanner />
      <section className="mine">
        <h2>{mine.length > 0 ? "Your routes" : "Is your route running normally?"}</h2>
        {mine.length > 0 && (
          <ul className="myroutes">
            {mine.map((r) => (
              <MyRoute key={r} route={r} alerts={alerts} seen={seen.data?.routes} onRemove={() => remove(r)} />
            ))}
          </ul>
        )}
        <form onSubmit={submit} className="row">
          <label htmlFor="add-route">{mine.length > 0 ? "Add another route" : "Add the routes you ride"}</label>
          <div className="field">
            <input id="add-route" value={input} onChange={(e) => setInput(e.target.value)}
              placeholder="3 or Red Line" autoComplete="off" enterKeyHint="done"
              aria-invalid={inputError !== ""} aria-describedby="add-error" />
            <button type="submit">Add</button>
          </div>
          <p id="add-error" className="err" role="alert">{inputError}</p>
        </form>
      </section>

      {!alerts && (
        <p className="empty">{error ? "Can't reach the server yet. Trying again every few seconds." : "Loading alerts"}</p>
      )}
      {alerts && (
        <>
          <section>
            <div className="head">
              <h2>Across Calgary now</h2>
              <input type="search" value={filter} onChange={(e) => setFilter(e.target.value)}
                placeholder="Search route, street or stop" aria-label="Search all alerts" />
            </div>
            {now.length > 0 ? <AlertList alerts={now} /> : (
              <p className="empty">{filter ? `Nothing in effect now matches “${filter}”.` : "No alerts are in effect right now."}</p>
            )}
          </section>
          {later.length > 0 && (
            <section>
              <h2>Starting later</h2>
              <AlertList alerts={later} />
            </section>
          )}
        </>
      )}

      <section id="email">
        <h2>Get an email when your route has a problem</h2>
        <SubscribeForm key={mine.join()} initial={mine.join(", ")} />
      </section>
    </main>
  );
}

function MyRoute({ route, alerts, seen, onRemove }: {
  route: string; alerts?: Disruption[]; seen?: RouteSummary[]; onRemove: () => void;
}) {
  const { now, later } = splitByTime((alerts ?? []).filter((d) => d.routes.includes(route)));
  const name = routeName(route);
  const worst = now[0];
  const unknown = alerts && seen && !worst && later.length === 0 && !name && !seen.some((s) => s.route === route);

  return (
    <li>
      <RoutePlate route={route} />
      <Link className="verdict" href={`/route/${route}`}>
        {name && <span className="when">{name}</span>}
        {!alerts ? <strong>Checking</strong> : worst ? (
          <>
            <strong className={`effect ${severity(worst.effect)}`}>
              {sentence(worst.effect)}{now.length > 1 && ` and ${plural(now.length - 1, "other alert")}`}
            </strong>
            <span>{worst.header}</span>
          </>
        ) : (
          <>
            <strong className="effect clear">No alerts now</strong>
            {later.length > 0 && <span>{plural(later.length, "alert")} starting later</span>}
            {unknown && <span>None in the last 90 days either. Is the number right?</span>}
          </>
        )}
      </Link>
      <button type="button" className="quiet" onClick={onRemove} aria-label={`Remove route ${route}`}>Remove</button>
    </li>
  );
}
