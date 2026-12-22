/** Names riders use for routes the feed only numbers. */
const NAMES: Record<string, string> = {
  "201": "Red Line",
  "202": "Blue Line",
  "300": "BRT Airport",
  "301": "BRT North",
  "302": "BRT Southeast",
  "303": "MAX Orange",
  "304": "MAX Yellow",
  "306": "MAX Teal",
  "307": "MAX Purple",
};

const ALIASES: Record<string, string> = {
  red: "201", redline: "201", blue: "202", blueline: "202", airport: "300",
  orange: "303", maxorange: "303", yellow: "304", maxyellow: "304",
  teal: "306", maxteal: "306", purple: "307", maxpurple: "307",
};

export function routeName(route: string): string | null {
  return NAMES[route] ?? null;
}

/** Turns "route 3", "Red Line" or "max teal" into a feed route number. */
export function parseRoute(input: string): string | null {
  const key = input.toLowerCase().replace(/^(route|bus|ctrain)\s+/, "").replace(/[\s-]/g, "");
  if (ALIASES[key]) return ALIASES[key];
  return /^\d{1,3}$/.test(key) ? String(Number(key)) : null;
}
