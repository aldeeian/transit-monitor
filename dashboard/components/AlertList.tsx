import { Disruption, sentence, severity, whenText } from "@/lib/api";
import RoutePlate from "@/components/RoutePlate";

const SHOWN = 8;

export default function AlertList({ alerts, hideRoute }: { alerts: Disruption[]; hideRoute?: string }) {
  return (
    <ul className="alerts">
      {alerts.map((d) => {
        const routes = d.routes.filter((r) => r !== hideRoute);
        const more = d.description && d.description !== d.header;
        return (
          <li key={d.id}>
            <p className={`effect ${severity(d.effect)}`}>{sentence(d.effect)}</p>
            <p className="what">{d.header || "Calgary Transit gave no details."}</p>
            <p className="when">{whenText(d)}</p>
            {routes.length > 0 && (
              <div className="plates">
                {hideRoute && <span className="when">Also affects</span>}
                {routes.slice(0, SHOWN).map((r) => <RoutePlate key={r} route={r} />)}
                {routes.length > SHOWN && <span className="when">and {routes.length - SHOWN} more</span>}
              </div>
            )}
            {more && (
              <details>
                <summary>Full notice{d.stops.length > 0 ? " and stops" : ""}</summary>
                <p className="notice">{d.description}</p>
              </details>
            )}
          </li>
        );
      })}
    </ul>
  );
}
