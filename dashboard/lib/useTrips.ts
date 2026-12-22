"use client";

import { savedList } from "@/lib/savedList";

export type Spot = { label: string; lat: number; lon: number };
export type Trip = {
  id: string;
  from: Spot;
  to: Spot;
  walk: number; // minutes from the door to "from"
  arriveBy: string; // "08:30", or "" to leave as soon as makes sense
};

const isSpot = (x: unknown): x is Spot => {
  const s = x as Spot | null;
  return typeof s?.label === "string" && typeof s.lat === "number" && typeof s.lon === "number";
};
const store = savedList("my-trips", (x): x is Trip => {
  const t = x as Trip | null;
  return typeof t?.id === "string" && isSpot(t.from) && isSpot(t.to) &&
    typeof t.walk === "number" && typeof t.arriveBy === "string";
});

/** Saved trips, kept only in this browser. */
export function useTrips() {
  return {
    trips: store.useList(),
    add: (t: Omit<Trip, "id">) =>
      store.write([{ ...t, id: String(Date.now()) }, ...store.read()].slice(0, 6)),
    update: (id: string, change: Partial<Trip>) =>
      store.write(store.read().map((t) => (t.id === id ? { ...t, ...change } : t))),
    remove: (id: string) => store.write(store.read().filter((t) => t.id !== id)),
  };
}
