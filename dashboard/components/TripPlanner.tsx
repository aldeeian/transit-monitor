"use client";

import { useEffect, useState } from "react";
import { plural } from "@/lib/api";
import { Journey, Ride, clock, dayNote, fetchPlan, problemText } from "@/lib/plan";
import { Spot, Trip, useTrips } from "@/lib/useTrips";
import { usePolledData } from "@/lib/usePolledData";
import PlaceInput from "@/components/PlaceInput";
import RoutePlate from "@/components/RoutePlate";

export default function TripPlanner() {
  const { trips, add, update, remove } = useTrips();
  const [adding, setAdding] = useState(false);

  return (
    <section>
      <h1>When should I leave?</h1>
      {trips.map((t) => (
        <TripCard key={t.id} trip={t} onChange={(c) => update(t.id, c)} onRemove={() => remove(t.id)} />
      ))}
      {trips.length === 0 || adding ? (
        <TripForm onSave={(t) => { add(t); setAdding(false); }} onCancel={trips.length > 0 ? () => setAdding(false) : undefined} />
      ) : (
        <button type="button" className="second" onClick={() => setAdding(true)}>Add another trip</button>
      )}
    </section>
  );
}

function TripForm({ onSave, onCancel }: { onSave: (t: Omit<Trip, "id">) => void; onCancel?: () => void }) {
  const [from, setFrom] = useState<Spot | null>(null);
  const [to, setTo] = useState<Spot | null>(null);
  const [walk, setWalk] = useState("5");
  const [arriveBy, setArriveBy] = useState("");
  const [here, setHere] = useState(false); // "from" is the rider's own location
  const [note, setNote] = useState("");

  const locate = () => {
    setNote("Finding you");
    navigator.geolocation.getCurrentPosition(
      ({ coords }) => {
        // Three decimals is about 100 m: near enough for a walk, vaguer than an address.
        const round = (x: number) => Math.round(x * 1000) / 1000;
        setFrom({ label: "My location", lat: round(coords.latitude), lon: round(coords.longitude) });
        setHere(true);
        setNote("");
      },
      () => setNote("Couldn't get your location. Search for a stop near you instead."),
      { timeout: 10_000, maximumAge: 60_000 },
    );
  };
  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!from || !to) {
      setNote("Pick both places from the list that appears as you type.");
      return;
    }
    onSave({ from, to, walk: here ? 0 : Math.min(60, Math.max(0, Number(walk) || 0)), arriveBy });
  };

  return (
    <form onSubmit={submit} className="tripform">
      <PlaceInput label="From" value={from} placeholder="Stop or station near you"
        onPick={(s) => { setFrom(s); setHere(false); setNote(""); }}>
        <button type="button" className="quiet" onClick={locate}>Use my location</button>
      </PlaceInput>
      <PlaceInput label="To" value={to} placeholder="Chinook, 17 Ave 14 St" onPick={(s) => { setTo(s); setNote(""); }} />
      {!here && (
        <div>
          <label htmlFor="trip-walk">Minutes to walk there</label>
          <input id="trip-walk" type="number" inputMode="numeric" min={0} max={60} value={walk} onChange={(e) => setWalk(e.target.value)} />
        </div>
      )}
      <div>
        <label htmlFor="trip-by">Arrive by (optional)</label>
        <input id="trip-by" type="time" value={arriveBy} onChange={(e) => setArriveBy(e.target.value)} />
      </div>
      <div className="actions">
        <button type="submit">Show my trip</button>
        {onCancel && <button type="button" className="quiet" onClick={onCancel}>Cancel</button>}
      </div>
      <p className="err" role="status">{note}</p>
    </form>
  );
}

function TripCard({ trip, onChange, onRemove }: { trip: Trip; onChange: (c: Partial<Trip>) => void; onRemove: () => void }) {
  const { data, error } = usePolledData(
    () => fetchPlan(trip), 30_000,
    [trip.from.lat, trip.from.lon, trip.to.lat, trip.to.lon, trip.walk, trip.arriveBy]);
  const [, tick] = useState(0);
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 10_000);
    return () => clearInterval(t);
  }, []);
  const plan = data && "plan" in data ? data.plan : null;

  return (
    <article className="trip">
      <div className="triphead">
        <h2>{trip.from.label} to {trip.to.label}</h2>
        <button type="button" className="quiet" onClick={onRemove}
          aria-label={`Remove trip from ${trip.from.label} to ${trip.to.label}`}>Remove</button>
      </div>
      <div className="by">
        <label htmlFor={`by-${trip.id}`}>Arrive by</label>
        <input id={`by-${trip.id}`} type="time" value={trip.arriveBy} onChange={(e) => onChange({ arriveBy: e.target.value })} />
        {trip.arriveBy && <button type="button" className="quiet" onClick={() => onChange({ arriveBy: "" })}>Leave now instead</button>}
      </div>

      {!data && <p className="empty">{error ? "Loading the bus schedule. This can take a minute." : "Finding the best way"}</p>}
      {data && "reason" in data && <p className="empty">{data.reason[0].toUpperCase() + data.reason.slice(1)}.</p>}
      {plan?.problem && <p className="problem">{problemText(plan.problem)}</p>}
      {plan?.best && (
        <>
          <p className="leave" aria-live="polite">
            <strong>{leaveText(plan.best)}</strong>
            <span>{dayNote(plan.best.arrive_at) && `${dayNote(plan.best.arrive_at)}, `}arrive {clock(plan.best.arrive_at)}</span>
          </p>
          <Steps j={plan.best} />
          {plan.backup && <Other title="Backup plan" note="uses different routes" j={plan.backup} />}
          {plan.later && <Other title="If you miss it" j={plan.later} />}
        </>
      )}
      {plan && plan.walk_min > 0 && (
        <p className="when">Or walk the whole way in about {plan.walk_min} min.</p>
      )}
    </article>
  );
}

function leaveText(j: Journey): string {
  const min = Math.floor((new Date(j.leave_at).getTime() - Date.now()) / 60_000);
  if (min <= 0) return "Leave now";
  return min < 60 ? `Leave in ${min} min` : `Leave at ${clock(j.leave_at)}`;
}

function Other({ title, note, j }: { title: string; note?: string; j: Journey }) {
  return (
    <details className="other">
      <summary>
        <span><strong>{title}</strong>{note && <span className="when"> {note}</span>}</span>
        <span className="plates">
          {j.rides.map((r, i) => <span key={i} className="plate">{r.route}</span>)}
          <span>leave {clock(j.leave_at)}, arrive {clock(j.arrive_at)}</span>
        </span>
      </summary>
      <Steps j={j} />
    </details>
  );
}

function Steps({ j }: { j: Journey }) {
  return (
    <ol className="steps">
      {j.rides.map((r, i) => {
        const walk = i === 0 ? j.walk_min : r.change_walk_min;
        return (
          <li key={i}>
            <RoutePlate route={r.route} />
            <div>
              {walk > 0 && <p className="when">Walk {walk} min to {r.from}</p>}
              <p><strong>{clock(r.depart)}</strong> from {r.from}, stop {r.from_id}</p>
              <Timing r={r} />
              <p className="when">Toward {titleCase(r.headsign)}. Get off at {r.to}, {plural(r.stops, "stop")}, {clock(r.arrive)}</p>
            </div>
          </li>
        );
      })}
      {j.end_walk_min > 0 && <li className="last when">Then walk {j.end_walk_min} min</li>}
    </ol>
  );
}

function Timing({ r }: { r: Ride }) {
  if (!r.live) return <p className="when">Scheduled time, not tracked live yet</p>;
  if (r.late_min >= 2) return <p className="effect slow">Live: {r.late_min} min late</p>;
  if (r.late_min <= -2) return <p className="effect slow">Live: {-r.late_min} min early</p>;
  return <p className="effect clear">Live: on time</p>;
}

function titleCase(s: string): string {
  return s.toLowerCase().replace(/(^|[\s\-/(])([a-z])/g, (_, a: string, b: string) => a + b.toUpperCase());
}
