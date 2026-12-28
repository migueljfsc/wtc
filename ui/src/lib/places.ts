// The environments and services that an event changes. No "@/" imports: Node's test
// runner loads this file directly.

interface Place {
  env?: string;
  cluster?: string;
  service?: string;
}

interface Placed extends Place {
  /** Every place, when there is more than one. */
  places?: Place[];
}

const names = (e: Placed, field: "env" | "service"): string[] =>
  [...new Set([e, ...(e.places ?? [])].map((p) => p[field]))].filter((n): n is string => !!n);

/** Its own environment first. */
export const envsOf = (e: Placed) => names(e, "env");

/** Its own service first. */
export const servicesOf = (e: Placed) => names(e, "service");

/**
 * What an event did in one environment, and one cluster if given: the event once for each
 * service that it changed there, with only the places of that service.
 */
export function eachServiceIn<E extends Placed>(e: E, env: string, cluster?: string): E[] {
  const here = (p: Place) => p.env === env && (cluster === undefined || p.cluster === cluster);
  if (!e.places?.length) return here(e) ? [e] : [];
  const places = e.places.filter(here);
  return [...new Set(places.map((p) => p.service))].map((service) => {
    const own = places.filter((p) => p.service === service);
    return { ...e, env, cluster: own[0].cluster, service, places: own };
  });
}

/** "api, web and cart", cut short if it is long. */
export function listed(names: string[]): string {
  const shown = names.length > 4 ? [...names.slice(0, 3), `${names.length - 3} more`] : names;
  return shown.length > 1 ? `${shown.slice(0, -1).join(", ")} and ${shown[shown.length - 1]}` : (shown[0] ?? "");
}
