// The environments and services that an event changes. No "@/" imports: Node's test
// runner loads this file directly.

interface Placed {
  env?: string;
  service?: string;
  /** Every place, when there is more than one. */
  places?: { env?: string; service?: string }[];
}

const names = (e: Placed, field: "env" | "service"): string[] =>
  [...new Set([e, ...(e.places ?? [])].map((p) => p[field]))].filter((n): n is string => !!n);

/** Its own environment first. */
export const envsOf = (e: Placed) => names(e, "env");

/** Its own service first. */
export const servicesOf = (e: Placed) => names(e, "service");

/** "api, web and cart", cut short if it is long. */
export function listed(names: string[]): string {
  const shown = names.length > 4 ? [...names.slice(0, 3), `${names.length - 3} more`] : names;
  return shown.length > 1 ? `${shown.slice(0, -1).join(", ")} and ${shown[shown.length - 1]}` : (shown[0] ?? "");
}
