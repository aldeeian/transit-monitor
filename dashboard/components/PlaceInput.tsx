"use client";

import { useEffect, useId, useRef, useState } from "react";
import { getJSON } from "@/lib/api";
import type { Spot } from "@/lib/useTrips";

type Place = Spot & { routes: string[] };

/** A search box for stations and stops. Picking one fills it in. */
export default function PlaceInput({ label, value, onPick, placeholder, children }: {
  label: string; value: Spot | null; onPick: (s: Spot | null) => void; placeholder: string; children?: React.ReactNode;
}) {
  const id = useId();
  const [text, setText] = useState("");
  const [found, setFound] = useState<Place[] | null>(null);
  const [active, setActive] = useState(0);
  const [note, setNote] = useState("");
  const latest = useRef(0);

  useEffect(() => {
    const q = text.trim();
    if (value || q.length < 2) return;
    const turn = ++latest.current;
    const timer = setTimeout(async () => {
      try {
        const { places } = await getJSON<{ places: Place[] }>(`/api/places?q=${encodeURIComponent(q)}`);
        if (turn !== latest.current) return;
        setFound(places);
        setActive(0);
        setNote(places.length === 0 ? "No stop matches that. Try a street, a station or a stop number." : "");
      } catch {
        if (turn === latest.current) setNote("Stop search isn't ready yet. Try again in a moment.");
      }
    }, 200);
    return () => clearTimeout(timer);
  }, [text, value]);

  const pick = (p: Place) => {
    latest.current++;
    onPick({ label: p.label, lat: p.lat, lon: p.lon });
    setFound(null);
    setText("");
  };
  const open = !value && found !== null && found.length > 0;

  return (
    <div className="place">
      <label htmlFor={id}>{label}</label>
      <input id={id} role="combobox" aria-expanded={open} aria-controls={`${id}-list`} aria-autocomplete="list"
        aria-activedescendant={open ? `${id}-${active}` : undefined} autoComplete="off"
        placeholder={placeholder} value={value ? value.label : text}
        onFocus={(e) => value && e.target.select()}
        onChange={(e) => {
          if (value) onPick(null);
          setText(e.target.value);
          if (e.target.value.trim().length < 2) { setFound(null); setNote(""); }
        }}
        onKeyDown={(e) => {
          if (!open) return;
          if (e.key === "ArrowDown") { e.preventDefault(); setActive((active + 1) % found.length); }
          else if (e.key === "ArrowUp") { e.preventDefault(); setActive((active + found.length - 1) % found.length); }
          else if (e.key === "Enter") { e.preventDefault(); pick(found[active]); }
          else if (e.key === "Escape") setFound(null);
        }} />
      {open && (
        <ul id={`${id}-list`} role="listbox" className="options">
          {found.map((p, i) => (
            <li key={`${p.label}${p.lat}`} id={`${id}-${i}`} role="option" aria-selected={i === active}
              onMouseDown={(e) => { e.preventDefault(); pick(p); }} onMouseEnter={() => setActive(i)}>
              <span>{p.label}</span>
              <span className="when">{p.routes.slice(0, 5).join(", ")}{p.routes.length > 5 && " …"}</span>
            </li>
          ))}
        </ul>
      )}
      {children}
      {!value && note && <p className="err" role="status">{note}</p>}
    </div>
  );
}
