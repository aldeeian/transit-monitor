"use client";

import { savedList } from "@/lib/savedList";

const store = savedList("my-routes", (x): x is string => typeof x === "string");

/** The routes this rider cares about, kept only in their own browser. */
export function useMyRoutes() {
  return {
    routes: store.useList(),
    add: (r: string) => !store.read().includes(r) && store.write([...store.read(), r].slice(0, 20)),
    remove: (r: string) => store.write(store.read().filter((x) => x !== r)),
  };
}
