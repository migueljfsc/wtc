// Which alerts a deploy may have set off. No "@/" imports: Node's test runner loads
// this file directly.

interface Place {
  service: string;
  env: string;
}

/** Same service, or the same env when either of them names no service. */
export function mayComeFrom(alert: Place, deploy: Place): boolean {
  if (alert.service && deploy.service) return alert.service === deploy.service;
  return !!alert.env && alert.env === deploy.env;
}
