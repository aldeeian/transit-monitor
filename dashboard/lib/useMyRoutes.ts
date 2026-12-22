"use client";

import { useSyncExternalStore } from "react";

const KEY = "my-routes";
const EMPTY: string[] = [];
const listeners = new Set<() => void>();
let current: string[] | null = null;

function read(): string[] {
  if (current) return current;
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(KEY) ?? "[]");
    current = Array.isArray(parsed) ? parsed.filter((r) => typeof r === "string") : [];
  } catch {
    current = [];
  }
  return current;
}

function write(next: string[]) {
  current = next;
  try {
    localStorage.setItem(KEY, JSON.stringify(next));
  } catch {
    // private mode: the list still works until the tab closes
  }
  listeners.forEach((l) => l());
}

function subscribe(listener: () => void) {
  const fromOtherTab = (e: StorageEvent) => {
    if (e.key !== KEY) return;
    current = null;
    listener();
  };
  listeners.add(listener);
  window.addEventListener("storage", fromOtherTab);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", fromOtherTab);
  };
}

/** The routes this rider cares about, kept only in their own browser. */
export function useMyRoutes() {
  const routes = useSyncExternalStore(subscribe, read, () => EMPTY);
  return {
    routes,
    add: (r: string) => !read().includes(r) && write([...read(), r].slice(0, 20)),
    remove: (r: string) => write(read().filter((x) => x !== r)),
  };
}
