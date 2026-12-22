"use client";

import { useSyncExternalStore } from "react";

/** A list kept only in this browser, shared by every component and tab. */
export function savedList<T>(key: string, isItem: (x: unknown) => x is T) {
  const empty: T[] = [];
  const listeners = new Set<() => void>();
  let current: T[] | null = null;

  const read = (): T[] => {
    if (current) return current;
    try {
      const parsed: unknown = JSON.parse(localStorage.getItem(key) ?? "[]");
      current = Array.isArray(parsed) ? parsed.filter(isItem) : [];
    } catch {
      current = [];
    }
    return current;
  };
  const write = (next: T[]) => {
    current = next;
    try {
      localStorage.setItem(key, JSON.stringify(next));
    } catch {
      // private mode: the list still works until the tab closes
    }
    listeners.forEach((l) => l());
  };
  const subscribe = (listener: () => void) => {
    const fromOtherTab = (e: StorageEvent) => {
      if (e.key !== key) return;
      current = null;
      listener();
    };
    listeners.add(listener);
    window.addEventListener("storage", fromOtherTab);
    return () => {
      listeners.delete(listener);
      window.removeEventListener("storage", fromOtherTab);
    };
  };
  const useList = () => useSyncExternalStore(subscribe, read, () => empty);
  return { read, write, useList };
}
