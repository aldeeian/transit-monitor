import Link from "next/link";
import { routeName } from "@/lib/routes";

/** A route number set like the sign on the front of a bus. */
export default function RoutePlate({ route, big = false }: { route: string; big?: boolean }) {
  const name = routeName(route);
  if (big) return <span className="plate big">{route}</span>;
  return (
    <Link className="plate" href={`/route/${encodeURIComponent(route)}`} aria-label={`Route ${route}${name ? `, ${name}` : ""}`}>
      {route}
    </Link>
  );
}
